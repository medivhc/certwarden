package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/agent"
	"github.com/medivhc/certwarden/internal/api"
	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/distribution"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type distributionEnv struct {
	fixture *fixture
	tokens  *auth.Service
	dist    *distribution.Service
	admin   *httptest.Server
	api     *httptest.Server
}

func newDistributionEnv(t *testing.T) *distributionEnv {
	t.Helper()
	f := newFixture(t)
	signingKey, err := cryptox.GenerateSigningKey()
	if err != nil {
		t.Fatalf("GenerateSigningKey: %v", err)
	}
	keyring, err := auth.NewKeyring(signingKey)
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	tokens := auth.NewService(f.store, keyring, 15*time.Minute, 2*time.Minute)
	dist := distribution.New(f.store, f.repo, tokens, distribution.Options{RefreshTTL: time.Hour})
	adminAPI := api.NewAdminAPI(f.store)
	adminAPI.SetTokens(tokens, time.Hour)
	adminAPI.Version = "test"
	adminAPI.Started = time.Now().UTC()
	agentAPI := api.NewAgentAPI(tokens, dist, dist, dist)
	agentAPI.SetAgents(f.store, time.Now)
	return &distributionEnv{
		fixture: f,
		tokens:  tokens,
		dist:    dist,
		admin:   httptest.NewServer(adminAPI.Routes()),
		api:     httptest.NewServer(agentAPI.Routes()),
	}
}

func (e *distributionEnv) close() {
	e.admin.Close()
	e.api.Close()
}

type createdAgent struct {
	AgentID     string    `json:"agent_id"`
	Name        string    `json:"name"`
	EnrollToken string    `json:"enroll_token"`
	EnrollUntil time.Time `json:"enroll_expires_at"`
	Grants      []string  `json:"grants"`
}

func createAgent(t *testing.T, baseURL, name string, grants []string) createdAgent {
	t.Helper()
	body, err := json.Marshal(map[string]any{"name": name, "grants": grants})
	if err != nil {
		t.Fatalf("marshal create agent: %v", err)
	}
	resp, err := http.Post(baseURL+"/v1/admin/agents", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("create agent status = %d, body = %s", resp.StatusCode, data)
	}
	var created createdAgent
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode create agent: %v", err)
	}
	if created.AgentID == "" || created.EnrollToken == "" {
		t.Fatalf("create agent response = %+v", created)
	}
	return created
}

func enrollAgent(t *testing.T, env *distributionEnv, name string, grants []string) (*agent.Client, *agent.Keys, *protocol.EnrollResponse) {
	t.Helper()
	created := createAgent(t, env.admin.URL, name, grants)
	keys, err := agent.LoadOrCreateKeys(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateKeys: %v", err)
	}
	signingPEM, err := keys.SigningPublicPEM()
	if err != nil {
		t.Fatalf("SigningPublicPEM: %v", err)
	}
	encryptionKey, err := keys.EncryptionPublicKey()
	if err != nil {
		t.Fatalf("EncryptionPublicKey: %v", err)
	}
	cfg := config.AgentConfig{ServerURL: env.api.URL, HTTPTimeout: "5s"}
	client := agent.NewClient(cfg)
	resp, err := client.Enroll(context.Background(), protocol.EnrollRequest{
		EnrollToken:         created.EnrollToken,
		Name:                name,
		AgentVersion:        "test",
		SigningPublicKey:    signingPEM,
		EncryptionPublicKey: encryptionKey,
	})
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	client.SetSession(resp.AgentID, resp.AccessToken, keys.Signing, resp.AccessExpiresAt)
	return client, keys, resp
}

func TestDistributionEnrollNameMismatchKeepsToken(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()

	created := createAgent(t, env.admin.URL, "node-1", []string{"example.com"})
	keys, err := agent.LoadOrCreateKeys(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateKeys: %v", err)
	}
	signingPEM, err := keys.SigningPublicPEM()
	if err != nil {
		t.Fatalf("SigningPublicPEM: %v", err)
	}
	encryptionKey, err := keys.EncryptionPublicKey()
	if err != nil {
		t.Fatalf("EncryptionPublicKey: %v", err)
	}
	client := agent.NewClient(config.AgentConfig{ServerURL: env.api.URL, HTTPTimeout: "5s"})
	req := protocol.EnrollRequest{
		EnrollToken:         created.EnrollToken,
		Name:                "typo-node",
		AgentVersion:        "test",
		SigningPublicKey:    signingPEM,
		EncryptionPublicKey: encryptionKey,
	}
	if _, err := client.Enroll(context.Background(), req); err == nil {
		t.Fatal("enroll with a mismatched agent name succeeded")
	}

	// The one-time token must survive the rejected attempt: correcting the
	// name and retrying with the same token has to enroll successfully.
	req.Name = "node-1"
	resp, err := client.Enroll(context.Background(), req)
	if err != nil {
		t.Fatalf("retry after name mismatch: %v", err)
	}
	if resp.AgentID != created.AgentID || resp.RefreshToken == "" {
		t.Fatalf("enroll response = %+v", resp)
	}
}

func TestDistributionEnrollListFetchReportAndRevoke(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()

	client, keys, enrolled := enrollAgent(t, env, "node-1", []string{"example.com", "*.example.com"})
	if enrolled.AgentID == "" || enrolled.RefreshToken == "" {
		t.Fatalf("enroll response = %+v", enrolled)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	certs, err := client.ListCertificates(ctx, "example.com")
	if err != nil {
		t.Fatalf("ListCertificates: %v", err)
	}
	if len(certs) != 1 || certs[0].ID != env.fixture.cert.ID {
		t.Fatalf("certificates = %+v", certs)
	}
	if certs[0].BundleETag == "" {
		t.Fatal("bundle etag is empty")
	}

	bundle, etag, err := client.FetchBundle(ctx, certs[0].ID, "")
	if err != nil {
		t.Fatalf("FetchBundle: %v", err)
	}
	if etag != certs[0].BundleETag {
		t.Fatalf("etag = %q, want %q", etag, certs[0].BundleETag)
	}
	if bundle.DigestSHA256 == "" || bundle.FingerprintSHA256 != env.fixture.cert.FingerprintSHA256 {
		t.Fatalf("bundle = %+v", bundle)
	}
	sealed, err := base64.RawURLEncoding.DecodeString(bundle.SealedPrivateKey)
	if err != nil {
		t.Fatalf("decode sealed key: %v", err)
	}
	privatePEM, err := cryptox.OpenPrivateKey(keys.Encryption, sealed)
	if err != nil {
		t.Fatalf("OpenPrivateKey: %v", err)
	}
	if _, err := certutil.ParsePrivateKey(privatePEM); err != nil {
		t.Fatalf("opened private key: %v", err)
	}

	if _, _, err := client.FetchBundle(ctx, certs[0].ID, etag); !errors.Is(err, agent.ErrNotModified) {
		t.Fatalf("conditional fetch = %v, want ErrNotModified", err)
	}

	if err := client.Report(ctx, protocol.AgentReport{
		CertificateID:     env.fixture.cert.ID,
		Version:           certs[0].CurrentVersion,
		FingerprintSHA256: certs[0].FingerprintSHA256,
		InstalledAt:       env.fixture.now,
		ReloadStatus:      "ok",
	}); err != nil {
		t.Fatalf("Report: %v", err)
	}
	reports, err := env.fixture.store.ListReports(ctx, env.fixture.cert.ID)
	if err != nil {
		t.Fatalf("ListReports: %v", err)
	}
	if len(reports) != 1 || reports[0].AgentID != enrolled.AgentID || reports[0].ReloadStatus != "ok" {
		t.Fatalf("reports = %+v", reports)
	}

	agentRecord, err := env.fixture.store.GetAgent(ctx, enrolled.AgentID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if agentRecord.Status != model.AgentActive {
		t.Fatalf("agent status = %s", agentRecord.Status)
	}

	// A second agent with an unrelated grant sees nothing and cannot fetch.
	other, _, otherEnrolled := enrollAgent(t, env, "node-2", []string{"other.example"})
	otherCerts, err := other.ListCertificates(ctx, "")
	if err != nil {
		t.Fatalf("other ListCertificates: %v", err)
	}
	if len(otherCerts) != 0 {
		t.Fatalf("unauthorized agent saw %d certificates", len(otherCerts))
	}
	if _, _, err := other.FetchBundle(ctx, env.fixture.cert.ID, ""); err == nil {
		t.Fatal("unauthorized bundle fetch succeeded")
	} else {
		var httpErr *agent.HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusForbidden {
			t.Fatalf("unauthorized fetch error = %v", err)
		}
	}

	// Refresh rotation: the old refresh token can only be used once.
	refreshed, err := client.Refresh(ctx, enrolled.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if refreshed.RefreshToken == "" || refreshed.RefreshToken == enrolled.RefreshToken {
		t.Fatalf("refresh token was not rotated")
	}
	if _, err := client.Refresh(ctx, enrolled.RefreshToken); err == nil {
		t.Fatal("refresh token reuse succeeded")
	}
	if _, err := env.fixture.store.GetAgent(ctx, otherEnrolled.AgentID); err != nil {
		t.Fatalf("other agent should still exist: %v", err)
	}
}

func TestAgentRunnerInstallsAndReports(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()

	client, keys, enrolled := enrollAgent(t, env, "runner-node", []string{"example.com", "*.example.com"})
	stateDir := t.TempDir()
	outputDir := t.TempDir()
	state := agent.NewStateStore(filepath.Join(stateDir, "state.json"))
	initial := &agent.State{AgentID: enrolled.AgentID, RefreshToken: enrolled.RefreshToken}
	if err := state.Save(initial); err != nil {
		t.Fatalf("Save state: %v", err)
	}
	cfg := config.AgentConfig{
		ServerURL:     env.api.URL,
		AgentName:     "runner-node",
		StateDir:      stateDir,
		OutputDir:     outputDir,
		CheckInterval: "1h",
		Jitter:        "0s",
		RenewBefore:   "720h",
		HTTPTimeout:   "5s",
		Files:         config.FilesConfig{KeyMode: "0600", CertMode: "0644", KeepVersions: 2},
	}
	installer := agent.NewInstallerWithKey(cfg, keys.Encryption)
	runner := agent.NewRunner(cfg, client, installer, nil, state)
	runner.SetKeys(keys)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := runner.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	current := filepath.Join(outputDir, env.fixture.cert.ID, "current")
	for _, name := range []string{"cert.pem", "chain.pem", "fullchain.pem", "privkey.pem", "meta.json"} {
		info, err := os.Stat(filepath.Join(current, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "privkey.pem" && runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("privkey mode = %o", info.Mode().Perm())
		}
	}
	keyInfo, err := os.Stat(filepath.Join(current, "privkey.pem"))
	if err != nil || keyInfo.Size() == 0 {
		t.Fatalf("private key not installed: %v", err)
	}
	saved, err := state.Load()
	if err != nil {
		t.Fatalf("Load state: %v", err)
	}
	certState, ok := saved.Certificates[env.fixture.cert.ID]
	if !ok || certState.Version != 1 || !certState.ReloadOK {
		t.Fatalf("certificate state = %+v", saved.Certificates)
	}
	reports, err := env.fixture.store.ListReports(ctx, env.fixture.cert.ID)
	if err != nil {
		t.Fatalf("ListReports: %v", err)
	}
	if len(reports) != 1 || reports[0].AgentID != enrolled.AgentID || reports[0].ReloadStatus != "ok" {
		t.Fatalf("reports = %+v", reports)
	}

	// A second pass must use the ETag and leave the installation untouched.
	before, err := os.Stat(filepath.Join(current, "fullchain.pem"))
	if err != nil {
		t.Fatalf("stat fullchain: %v", err)
	}
	if err := runner.Once(ctx); err != nil {
		t.Fatalf("second Once: %v", err)
	}
	after, err := os.Stat(filepath.Join(current, "fullchain.pem"))
	if err != nil {
		t.Fatalf("stat fullchain: %v", err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("unchanged certificate was reinstalled")
	}
}

func TestAgentRunnerRejectsDigestMismatch(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()

	client, keys, _ := enrollAgent(t, env, "tamper-node", []string{"example.com", "*.example.com"})
	certs, err := client.ListCertificates(context.Background(), "")
	if err != nil || len(certs) != 1 {
		t.Fatalf("ListCertificates = %+v, %v", certs, err)
	}
	bundle, _, err := client.FetchBundle(context.Background(), certs[0].ID, "")
	if err != nil {
		t.Fatalf("FetchBundle: %v", err)
	}
	bundle.DigestSHA256 = "sha256:deadbeef"
	cfg := config.AgentConfig{OutputDir: t.TempDir(), StateDir: t.TempDir()}
	installer := agent.NewInstallerWithKey(cfg, keys.Encryption)
	if _, err := installer.Validate(context.Background(), bundle); err == nil {
		t.Fatal("tampered bundle passed validation")
	}
}
