package main

import (
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/telemetry"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// TestPebbleRealACME drives real ACME issuance and renewal through the same
// config -> runtime path used by serve. It is opt-in because it requires a
// running Pebble instance:
//
//	make pebble-integration
//
// Coverage: server.yaml parsing, persistent account registration, HTTP-01
// issuance, certrepo persistence, renewal scheduling, a second real issuance,
// and the stored version transition.
func TestPebbleRealACME(t *testing.T) {
	directory := os.Getenv("CERTWARDEN_PEBBLE_DIRECTORY")
	if directory == "" {
		t.Skip("set CERTWARDEN_PEBBLE_DIRECTORY (or run make pebble-integration) to exercise Pebble")
	}
	rootPath := os.Getenv("CERTWARDEN_PEBBLE_ROOT")
	minicaPath := os.Getenv("CERTWARDEN_PEBBLE_MINICA")
	port := os.Getenv("CERTWARDEN_PEBBLE_HTTP_PORT")
	domain := os.Getenv("CERTWARDEN_PEBBLE_DOMAIN")
	if rootPath == "" || port == "" {
		t.Fatal("CERTWARDEN_PEBBLE_ROOT and CERTWARDEN_PEBBLE_HTTP_PORT are required")
	}
	if _, err := strconv.Atoi(port); err != nil {
		t.Fatalf("CERTWARDEN_PEBBLE_HTTP_PORT %q: %v", port, err)
	}
	if domain == "" {
		domain = "localhost"
	}
	dataDir := t.TempDir()
	caBundle := filepath.Join(dataDir, "pebble-ca.pem")
	writeCAFile(t, caBundle, rootPath, minicaPath)
	configPath := filepath.Join(dataDir, "server.yaml")
	writePebbleConfig(t, configPath, dataDir, directory, port, caBundle)
	cfg, err := config.LoadServer(configPath)
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}

	st, err := store.Open(filepath.Join(dataDir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	master, _, err := loadOrCreateMasterKey(filepath.Join(dataDir, "master.key"))
	if err != nil {
		t.Fatalf("loadOrCreateMasterKey: %v", err)
	}
	repo := certrepo.NewService(st, master, dataDir)
	metrics := telemetry.NewMetrics()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	runtime, err := buildACMERuntime(ctx, cfg, st, repo, master, logger, metrics, nil)
	if err != nil {
		t.Fatalf("buildACMERuntime: %v", err)
	}
	if runtime == nil || runtime.issuer == nil || runtime.renewals == nil || runtime.orders == nil {
		t.Fatalf("runtime = %+v", runtime)
	}
	if runtime.defaultAccountID == "" {
		t.Fatal("default account was not registered")
	}
	storedAccount, err := st.GetAccount(ctx, runtime.defaultAccountID)
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	if storedAccount.KID == "" || storedAccount.AccountKeyEncPath == "" {
		t.Fatalf("stored account = %+v", storedAccount)
	}

	result, err := runtime.issuer.Issue(ctx, acme.IssueRequest{
		AccountID: runtime.defaultAccountID,
		Names:     []string{domain},
		KeyType:   protocol.KeyTypeECDSAP256,
		Challenge: protocol.ChallengeHTTP01,
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if len(result.CertPEM) == 0 || len(result.PrivateKeyPEM) == 0 || !result.NotAfter.After(result.NotBefore) {
		t.Fatalf("issue result = %+v", result)
	}

	cert, err := repo.SaveIssued(ctx, result, certrepo.IssueMeta{
		PrimaryDomain: domain,
		Names:         []string{domain},
		KeyType:       protocol.KeyTypeECDSAP256,
	})
	if err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}
	if cert.CurrentVersion != 1 {
		t.Fatalf("first version = %d", cert.CurrentVersion)
	}

	// Move the clock into the renewal window and let the production scheduler
	// perform a second real ACME issuance.
	now := result.NotAfter.Add(-time.Hour).UTC()
	runtime.renewals.SetClock(func() time.Time { return now })
	if err := runtime.renewals.Tick(ctx, now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := runtime.renewals.ProcessDue(ctx, now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	renewed, err := st.GetCertificate(ctx, cert.ID)
	if err != nil {
		t.Fatalf("GetCertificate: %v", err)
	}
	if renewed.CurrentVersion != 2 {
		t.Fatalf("renewed version = %d, want 2", renewed.CurrentVersion)
	}
	history, err := st.ListRenewals(ctx, cert.ID)
	if err != nil {
		t.Fatalf("ListRenewals: %v", err)
	}
	if len(history) == 0 || history[0].Status != model.RenewalSucceeded {
		t.Fatalf("renewal history = %+v", history)
	}
	version, err := st.GetCurrentVersion(ctx, cert.ID)
	if err != nil {
		t.Fatalf("GetCurrentVersion: %v", err)
	}
	if version.Version != 2 || version.NotAfter.IsZero() {
		t.Fatalf("current version = %+v", version)
	}
}

func writePebbleConfig(t *testing.T, path, dataDir, directory, port, caBundle string) {
	t.Helper()
	body := fmt.Sprintf(`listen: "127.0.0.1:0"
public_url: "http://localhost"
data_dir: %q
admin_socket: %q
acme:
  email: "pebble@example.com"
  challenge: "http-01"
  key_type: "ecdsa-p256"
  accept_tos: true
  http01_interface: "0.0.0.0"
  http01_port: %q
  dns_propagation_timeout: "5s"
  dns_propagation_interval: "100ms"
  ca_file: %q
  cas:
    - name: "pebble"
      directory_url: %q
renewal:
  before: "720h"
  check_interval: "1m"
  retry_backoff: ["15m", "1h"]
distribution:
  token_ttl: "15m"
  refresh_ttl: "720h"
  enroll_ttl: "24h"
  request_signature_skew: "120s"
alerts:
  webhook_url: ""
`, dataDir, filepath.Join(dataDir, "admin.sock"), port, caBundle, directory)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func writeCAFile(t *testing.T, path string, sources ...string) {
	t.Helper()
	var combined []byte
	for _, source := range sources {
		if source == "" {
			continue
		}
		pem, err := os.ReadFile(source)
		if err != nil {
			t.Fatalf("read CA %s: %v", source, err)
		}
		combined = append(combined, pem...)
	}
	if len(combined) == 0 {
		t.Fatal("empty CA bundle")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(combined) {
		t.Fatal("CA bundle has no certificates")
	}
	if err := os.WriteFile(path, combined, 0o600); err != nil {
		t.Fatalf("write CA bundle: %v", err)
	}
}
