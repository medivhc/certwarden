// Package integration exercises the renewal pipeline together with the
// readiness and metrics endpoints. It deliberately uses the real SQLite store
// and certificate repository while replacing only the ACME issuer.
package integration

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/api"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/health"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/renewal"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/telemetry"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type fakeIssuer struct {
	mu     sync.Mutex
	issued int
	err    error
}

func (f *fakeIssuer) Issue(_ context.Context, req acme.IssueRequest) (*acme.IssueResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.issued++
	return newIssueResult(req.Names, time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(90*24*time.Hour))
}

func (f *fakeIssuer) Revoke(context.Context, *model.Certificate, acme.RevocationReason) error {
	return nil
}

func (f *fakeIssuer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issued
}

func newIssueResult(names []string, notBefore, notAfter time.Time) (*acme.IssueResult, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             notBefore.UTC(),
		NotAfter:              notAfter.UTC(),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return &acme.IssueResult{
		CertPEM:       certPEM,
		FullchainPEM:  certPEM,
		PrivateKeyPEM: keyPEM,
		Serial:        serial.Text(16),
		NotBefore:     notBefore.UTC(),
		NotAfter:      notAfter.UTC(),
	}, nil
}

type fixture struct {
	store *store.SQLiteStore
	repo  *certrepo.Service
	cert  *model.Certificate
	now   time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	masterPath := filepath.Join(dir, "master.key")
	if err := os.WriteFile(masterPath, []byte("not-a-real-key-but-readable"), 0o600); err != nil {
		t.Fatalf("write master key: %v", err)
	}
	master := &cryptox.MasterKey{ID: "test"}
	master.Key[0] = 1
	repo := certrepo.NewService(st, master, dir)

	now := time.Now().UTC().Truncate(time.Second)
	seed, err := newIssueResult([]string{"example.com", "www.example.com"}, now.Add(-80*24*time.Hour), now.Add(10*24*time.Hour))
	if err != nil {
		t.Fatalf("seed certificate: %v", err)
	}
	cert, err := repo.SaveIssued(context.Background(), seed, certrepo.IssueMeta{
		PrimaryDomain: "example.com",
		Names:         []string{"example.com", "www.example.com"},
		KeyType:       protocol.KeyTypeECDSAP256,
	})
	if err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}
	return &fixture{store: st, repo: repo, cert: cert, now: now}
}

func TestRenewalPipelineAndMonitoringEndpoints(t *testing.T) {
	f := newFixture(t)

	metrics := telemetry.NewMetrics()
	issuer := &fakeIssuer{}
	scheduler := renewal.NewSchedulerWithOptions(f.store, issuer, renewal.Options{
		Before:        30 * 24 * time.Hour,
		CheckInterval: time.Minute,
		RetryBackoff:  []time.Duration{time.Minute},
		Saver:         f.repo,
		GC:            f.repo,
		Metrics:       metrics,
		Now:           func() time.Time { return f.now },
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	agentAPI := api.NewAgentAPI(nil, nil, nil, nil)
	agentAPI.SetMonitoring(health.NewChecker(health.StorePing(f.store)), metrics)
	routes := agentAPI.Routes()

	// Readiness must be green before any renewal work.
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz before renewal = %d, body = %s", rec.Code, rec.Body.String())
	}
	var ready health.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &ready); err != nil {
		t.Fatalf("decode readyz: %v", err)
	}
	if ready.Status != health.StatusReady || len(ready.Checks) != 1 {
		t.Fatalf("readyz = %+v", ready)
	}

	// Two scans must not enqueue duplicate renewals.
	if err := scheduler.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := scheduler.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("second Tick: %v", err)
	}
	history, err := f.store.ListRenewals(context.Background(), f.cert.ID)
	if err != nil {
		t.Fatalf("ListRenewals: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("renewals after two scans = %d, want 1", len(history))
	}

	if err := scheduler.ProcessDue(context.Background(), f.now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if issuer.count() != 1 {
		t.Fatalf("issuer calls = %d, want 1", issuer.count())
	}
	cert, err := f.store.GetCertificate(context.Background(), f.cert.ID)
	if err != nil {
		t.Fatalf("GetCertificate: %v", err)
	}
	if cert.CurrentVersion != 2 {
		t.Fatalf("current version = %d, want 2", cert.CurrentVersion)
	}
	if !cert.NotAfter.After(f.now.Add(80 * 24 * time.Hour)) {
		t.Fatalf("renewed not_after = %s, want ~90 days", cert.NotAfter)
	}
	versions, err := f.store.ListVersions(context.Background(), f.cert.ID)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 || !versions[0].IsCurrent {
		t.Fatalf("versions = %+v", versions)
	}
	history, _ = f.store.ListRenewals(context.Background(), f.cert.ID)
	if len(history) != 1 || history[0].Status != model.RenewalSucceeded {
		t.Fatalf("renewal history = %+v", history)
	}

	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `certwarden_renewals_total{result="succeeded"} 1`) {
		t.Fatalf("renewal metric missing:\n%s", body)
	}
	if !strings.Contains(body, `certwarden_http_requests_total{code="200",method="GET"}`) {
		t.Fatalf("HTTP metric missing:\n%s", body)
	}
}

func TestReadyzReportsClosedDatabase(t *testing.T) {
	f := newFixture(t)
	agentAPI := api.NewAgentAPI(nil, nil, nil, nil)
	agentAPI.SetMonitoring(health.NewChecker(health.StorePing(f.store)), telemetry.NewMetrics())
	routes := agentAPI.Routes()

	if err := f.store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz after close = %d, want 503", rec.Code)
	}
}
