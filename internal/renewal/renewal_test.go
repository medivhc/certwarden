package renewal

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type fakeIssuer struct {
	mu      sync.Mutex
	calls   int
	reqs    []acme.IssueRequest
	result  *acme.IssueResult
	issueFn func(acme.IssueRequest) (*acme.IssueResult, error)
	err     error
}

func (f *fakeIssuer) Issue(_ context.Context, req acme.IssueRequest) (*acme.IssueResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.reqs = append(f.reqs, req)
	if f.issueFn != nil {
		return f.issueFn(req)
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.result, nil
}

func (f *fakeIssuer) Revoke(context.Context, *model.Certificate, acme.RevocationReason) error {
	return nil
}

func (f *fakeIssuer) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeMetrics struct {
	mu      sync.Mutex
	results []string
}

func (m *fakeMetrics) ObserveRenewal(result string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.results = append(m.results, result)
}

func (m *fakeMetrics) count(result string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, got := range m.results {
		if got == result {
			n++
		}
	}
	return n
}

type tickMetrics struct {
	*fakeMetrics
	mu      sync.Mutex
	elapsed []time.Duration
}

func (m *tickMetrics) ObserveSchedulerTick(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.elapsed = append(m.elapsed, d)
}

func (m *tickMetrics) tickCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.elapsed)
}

type fakeAlerts struct {
	mu     sync.Mutex
	events []alerts.Event
	err    error
}

func (f *fakeAlerts) Notify(_ context.Context, event alerts.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
	return f.err
}

func (f *fakeAlerts) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

func (f *fakeAlerts) snapshot() []alerts.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]alerts.Event(nil), f.events...)
}

type fakeARI struct {
	start time.Time
	err   error
}

func (f fakeARI) RenewalWindow(context.Context, *model.Certificate, []string) (time.Time, error) {
	return f.start, f.err
}

type fixture struct {
	store   *store.SQLiteStore
	repo    *certrepo.Service
	now     time.Time
	cert    *model.Certificate
	metrics *fakeMetrics
}

func newFixture(t *testing.T, notAfter time.Time) *fixture {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	st, err := store.Open(filepath.Join(t.TempDir(), "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	master := &cryptox.MasterKey{ID: "test"}
	master.Key[0] = 1
	repo := certrepo.NewService(st, master, t.TempDir())
	result := issueResult(t, []string{"example.com", "www.example.com"}, now.Add(-time.Hour), notAfter)
	cert, err := repo.SaveIssued(context.Background(), result, certrepo.IssueMeta{
		PrimaryDomain: "example.com",
		Names:         []string{"example.com", "www.example.com"},
		KeyType:       protocol.KeyTypeECDSAP256,
	})
	if err != nil {
		t.Fatalf("SaveIssued seed: %v", err)
	}
	return &fixture{store: st, repo: repo, now: now, cert: cert, metrics: &fakeMetrics{}}
}

func newTestScheduler(t *testing.T, f *fixture, issuer acme.Issuer, opts Options) *Scheduler {
	t.Helper()
	opts.Before = 30 * 24 * time.Hour
	opts.Saver = f.repo
	opts.Metrics = f.metrics
	opts.Now = func() time.Time { return f.now }
	opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	opts.RetryBackoff = []time.Duration{15 * time.Minute, time.Hour}
	return NewSchedulerWithOptions(f.store, issuer, opts)
}

func issueResult(t *testing.T, names []string, notBefore, notAfter time.Time) *acme.IssueResult {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             notBefore.UTC(),
		NotAfter:              notAfter.UTC(),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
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
	}
}

func TestTickRecordsSchedulerDuration(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	metrics := &tickMetrics{fakeMetrics: &fakeMetrics{}}
	s := NewSchedulerWithOptions(f.store, &fakeIssuer{}, Options{
		Before:  30 * 24 * time.Hour,
		Saver:   f.repo,
		Metrics: metrics,
		Now:     func() time.Time { return f.now },
	})
	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if got := metrics.tickCount(); got != 1 {
		t.Fatalf("scheduler tick observations = %d, want 1", got)
	}
	if metrics.elapsed[0] < 0 {
		t.Fatalf("scheduler duration = %v", metrics.elapsed[0])
	}
}

func TestTickSchedulesOnceAndExecutesRenewal(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	issuer := &fakeIssuer{}
	issuer.issueFn = func(req acme.IssueRequest) (*acme.IssueResult, error) {
		return issueResult(t, req.Names, f.now.Add(-time.Hour), f.now.Add(90*24*time.Hour)), nil
	}
	s := newTestScheduler(t, f, issuer, Options{})

	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	history, err := f.store.ListRenewals(context.Background(), f.cert.ID)
	if err != nil {
		t.Fatalf("ListRenewals: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("renewals after first tick = %d, want 1", len(history))
	}
	if history[0].Status != model.RenewalScheduled || history[0].Trigger != model.RenewalTriggerScheduler {
		t.Fatalf("renewal = %+v", history[0])
	}
	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("second Tick: %v", err)
	}
	if again, _ := f.store.ListRenewals(context.Background(), f.cert.ID); len(again) != 1 {
		t.Fatalf("renewals after second tick = %d, want 1", len(again))
	}

	if err := s.ProcessDue(context.Background(), f.now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if issuer.callCount() != 1 {
		t.Fatalf("issuer calls = %d, want 1", issuer.callCount())
	}
	if got := issuer.reqs[0]; got.IdempotencyKey == "" || len(got.Names) != 2 {
		t.Fatalf("issue request = %+v", got)
	}
	cert, err := f.store.GetCertificate(context.Background(), f.cert.ID)
	if err != nil {
		t.Fatalf("GetCertificate: %v", err)
	}
	if cert.CurrentVersion != 2 {
		t.Fatalf("current version = %d, want 2", cert.CurrentVersion)
	}
	if got := cert.NotAfter; got.Before(f.now.Add(80 * 24 * time.Hour)) {
		t.Fatalf("renewed not_after = %s, want ~90d", got)
	}
	versions, err := f.store.ListVersions(context.Background(), f.cert.ID)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 || !versions[0].IsCurrent {
		t.Fatalf("versions = %+v", versions)
	}
	history, _ = f.store.ListRenewals(context.Background(), f.cert.ID)
	if len(history) != 1 || history[0].Status != model.RenewalSucceeded || history[0].FinishedAt == nil {
		t.Fatalf("renewal after execute = %+v", history)
	}
	if f.metrics.count("succeeded") != 1 {
		t.Fatalf("success metric = %d, want 1", f.metrics.count("succeeded"))
	}
}

func TestFailedRenewalSchedulesBackoffRetry(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	issuer := &fakeIssuer{err: errors.New("CA unavailable")}
	s := newTestScheduler(t, f, issuer, Options{})

	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := s.ProcessDue(context.Background(), f.now); err == nil {
		t.Fatal("ProcessDue expected failure")
	}
	history, _ := f.store.ListRenewals(context.Background(), f.cert.ID)
	if len(history) != 2 {
		t.Fatalf("renewals = %d, want failed + retry", len(history))
	}
	var failed, retry *model.Renewal
	for _, r := range history {
		switch r.Status {
		case model.RenewalFailed:
			failed = r
		case model.RenewalScheduled:
			retry = r
		}
	}
	if failed == nil || failed.Error == "" {
		t.Fatalf("failed renewal = %+v", failed)
	}
	if retry == nil {
		t.Fatalf("retry = %+v", history)
	}
	wantRetry := f.now.Add(15 * time.Minute)
	if delta := retry.ScheduledAt.Sub(wantRetry); delta < -time.Second || delta > time.Second {
		t.Fatalf("retry scheduled_at = %s, want %s", retry.ScheduledAt, wantRetry)
	}
	if f.metrics.count("failed") != 1 {
		t.Fatalf("failed metric = %d, want 1", f.metrics.count("failed"))
	}

	issuer.mu.Lock()
	issuer.err = nil
	issuer.issueFn = func(req acme.IssueRequest) (*acme.IssueResult, error) {
		return issueResult(t, req.Names, f.now.Add(-time.Hour), f.now.Add(90*24*time.Hour)), nil
	}
	issuer.mu.Unlock()
	f.now = f.now.Add(15 * time.Minute)
	if err := s.ProcessDue(context.Background(), f.now); err != nil {
		t.Fatalf("retry ProcessDue: %v", err)
	}
	cert, _ := f.store.GetCertificate(context.Background(), f.cert.ID)
	if cert.CurrentVersion != 2 {
		t.Fatalf("current version after retry = %d, want 2", cert.CurrentVersion)
	}
	loaded, err := f.store.GetRenewal(context.Background(), retry.ID)
	if err != nil {
		t.Fatalf("GetRenewal: %v", err)
	}
	if loaded.Status != model.RenewalSucceeded {
		t.Fatalf("retry result = %+v", loaded)
	}
}

func TestFailedRenewalSendsWebhookAlert(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	issuer := &fakeIssuer{err: errors.New("CA unavailable")}
	notifier := &fakeAlerts{}
	s := newTestScheduler(t, f, issuer, Options{Alerts: notifier})

	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := s.ProcessDue(context.Background(), f.now); err == nil {
		t.Fatal("ProcessDue expected failure")
	}
	events := notifier.snapshot()
	if len(events) != 1 {
		t.Fatalf("alerts = %d, want 1", len(events))
	}
	got := events[0]
	if got.Type != alerts.EventRenewalFailed || got.CertificateID != f.cert.ID {
		t.Fatalf("alert = %+v", got)
	}
	if got.PrimaryDomain != f.cert.PrimaryDomain || got.RenewalID == "" || got.Error == "" {
		t.Fatalf("alert missing context: %+v", got)
	}
	if got.NotAfter == nil || got.DaysLeft == nil {
		t.Fatalf("alert missing expiry context: %+v", got)
	}
	if got.Severity != "error" {
		t.Fatalf("severity = %q, want error", got.Severity)
	}
}

func TestSuccessfulRenewalDoesNotSendAlert(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	issuer := &fakeIssuer{}
	issuer.issueFn = func(req acme.IssueRequest) (*acme.IssueResult, error) {
		return issueResult(t, req.Names, f.now.Add(-time.Hour), f.now.Add(90*24*time.Hour)), nil
	}
	notifier := &fakeAlerts{}
	s := newTestScheduler(t, f, issuer, Options{Alerts: notifier})

	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := s.ProcessDue(context.Background(), f.now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if events := notifier.snapshot(); len(events) != 0 {
		t.Fatalf("alerts = %+v, want none", events)
	}
}

func TestARIDecisionControlsScheduleTime(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(20*24*time.Hour))
	issuer := &fakeIssuer{}
	ari := fakeARI{start: f.now.Add(5 * time.Minute)}
	s := newTestScheduler(t, f, issuer, Options{ARI: ari})

	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if history, _ := f.store.ListRenewals(context.Background(), f.cert.ID); len(history) != 0 {
		t.Fatalf("renewals before ARI window = %d, want 0", len(history))
	}
	f.now = f.now.Add(5 * time.Minute)
	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick at ARI window: %v", err)
	}
	history, _ := f.store.ListRenewals(context.Background(), f.cert.ID)
	if len(history) != 1 || history[0].Trigger != model.RenewalTriggerARI {
		t.Fatalf("renewal = %+v, want ARI trigger", history)
	}
}

func TestRequestFromAgentRateLimitAndCriticalBypass(t *testing.T) {
	ctx := context.Background()

	// Healthy certificate: a caller claiming days_left=1 must not bypass the
	// cooldown. The server derives remaining time from cert.NotAfter.
	f := newFixture(t, time.Now().UTC().Add(100*24*time.Hour))
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{})
	first, err := s.RequestFromAgent(ctx, f.cert.ID, "agt_1", "expiring", 1)
	if err != nil {
		t.Fatalf("first RequestFromAgent: %v", err)
	}
	if first.Trigger != model.RenewalTriggerAgent {
		t.Fatalf("trigger = %s", first.Trigger)
	}
	// Mark the first request failed so an active renewal no longer masks the
	// cooldown check.
	first.Status = model.RenewalFailed
	first.Error = "test"
	if err := f.store.UpdateRenewal(ctx, first); err != nil {
		t.Fatalf("UpdateRenewal: %v", err)
	}
	if _, err := s.RequestFromAgent(ctx, f.cert.ID, "agt_1", "again", 1); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("second request error = %v, want ErrRateLimited", err)
	}

	// Critical certificate: the server-derived <=7d window still bypasses the
	// cooldown even when the caller claims a healthy remainder.
	critical := newFixture(t, time.Now().UTC().Add(5*24*time.Hour))
	criticalScheduler := newTestScheduler(t, critical, &fakeIssuer{}, Options{})
	firstCritical, err := criticalScheduler.RequestFromAgent(ctx, critical.cert.ID, "agt_1", "critical", 60)
	if err != nil {
		t.Fatalf("first critical RequestFromAgent: %v", err)
	}
	firstCritical.Status = model.RenewalFailed
	firstCritical.Error = "test"
	if err := critical.store.UpdateRenewal(ctx, firstCritical); err != nil {
		t.Fatalf("UpdateRenewal critical: %v", err)
	}
	if _, err := criticalScheduler.RequestFromAgent(ctx, critical.cert.ID, "agt_1", "still critical", 60); err != nil {
		t.Fatalf("critical request: %v", err)
	}
}

func TestScheduleRejectsInactiveCertificate(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{})
	if err := f.store.SetCertificateStatus(context.Background(), f.cert.ID, model.CertificateRevoked, nil); err != nil {
		t.Fatalf("SetCertificateStatus: %v", err)
	}
	if _, err := s.Schedule(context.Background(), f.cert.ID, model.RenewalTriggerManual, f.now); !errors.Is(err, ErrInactiveCertificate) {
		t.Fatalf("Schedule error = %v, want ErrInactiveCertificate", err)
	}
}

func TestExecuteRequiresSaver(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{})
	s.SetCertificateSaver(nil)
	r, err := s.Schedule(context.Background(), f.cert.ID, model.RenewalTriggerManual, f.now)
	if err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	if err := s.Execute(context.Background(), r.ID); !errors.Is(err, ErrNoCertificateSaver) {
		t.Fatalf("Execute error = %v, want ErrNoCertificateSaver", err)
	}
}

func TestTickSchedulesAtExactRenewalWindowBoundary(t *testing.T) {
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, base.Add(30*24*time.Hour))
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{})

	if err := s.Tick(ctx, f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	active, err := f.store.GetActiveRenewal(ctx, f.cert.ID)
	if err != nil {
		t.Fatalf("GetActiveRenewal: %v", err)
	}
	if active.Trigger != model.RenewalTriggerScheduler || active.Status != model.RenewalScheduled {
		t.Fatalf("renewal = %+v", active)
	}
}

func TestTickDoesNotScheduleOneSecondOutsideWindow(t *testing.T) {
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, base.Add(30*24*time.Hour+time.Second))
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{})

	if err := s.Tick(ctx, f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if _, err := f.store.GetActiveRenewal(ctx, f.cert.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("renewal unexpectedly scheduled: %v", err)
	}
}

func TestRequestFromAgentSevenDayCriticalBoundary(t *testing.T) {
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second)

	eight := newFixture(t, base.Add(8*24*time.Hour))
	eightScheduler := newTestScheduler(t, eight, &fakeIssuer{}, Options{})
	first, err := eightScheduler.RequestFromAgent(ctx, eight.cert.ID, "agt_1", "eight days", 8)
	if err != nil {
		t.Fatalf("first RequestFromAgent: %v", err)
	}
	first.Status = model.RenewalFailed
	first.Error = "test"
	if err := eight.store.UpdateRenewal(ctx, first); err != nil {
		t.Fatalf("UpdateRenewal: %v", err)
	}
	// Claiming seven days does not change the server-derived eight days.
	if _, err := eightScheduler.RequestFromAgent(ctx, eight.cert.ID, "agt_1", "claimed seven", 7); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("eight-day request error = %v, want ErrRateLimited", err)
	}

	seven := newFixture(t, base.Add(7*24*time.Hour))
	sevenScheduler := newTestScheduler(t, seven, &fakeIssuer{}, Options{})
	first, err = sevenScheduler.RequestFromAgent(ctx, seven.cert.ID, "agt_1", "seven days", 7)
	if err != nil {
		t.Fatalf("first seven-day RequestFromAgent: %v", err)
	}
	first.Status = model.RenewalFailed
	first.Error = "test"
	if err := seven.store.UpdateRenewal(ctx, first); err != nil {
		t.Fatalf("UpdateRenewal seven: %v", err)
	}
	if _, err := sevenScheduler.RequestFromAgent(ctx, seven.cert.ID, "agt_1", "still seven", 8); err != nil {
		t.Fatalf("seven-day critical request: %v", err)
	}
}
