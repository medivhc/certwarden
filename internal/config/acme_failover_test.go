package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestServerACMEApplyDefaultsForRetryAndFailover(t *testing.T) {
	cfg := ServerConfig{DataDir: "/var/lib/certwarden"}
	cfg.applyDefaults()
	if cfg.ACME.Retry.MaxAttempts != 3 {
		t.Fatalf("max_attempts = %d, want 3", cfg.ACME.Retry.MaxAttempts)
	}
	if cfg.ACME.Retry.InitialBackoff != "2s" || cfg.ACME.Retry.MaxBackoff != "30s" {
		t.Fatalf("backoffs = %q/%q", cfg.ACME.Retry.InitialBackoff, cfg.ACME.Retry.MaxBackoff)
	}
	if cfg.ACME.Retry.Multiplier != 2 || cfg.ACME.Retry.Jitter != 0.2 {
		t.Fatalf("multiplier/jitter = %v/%v", cfg.ACME.Retry.Multiplier, cfg.ACME.Retry.Jitter)
	}
	if cfg.ACME.Failover.FailureThreshold != 3 || cfg.ACME.Failover.Cooldown != "5m" {
		t.Fatalf("failover = %+v", cfg.ACME.Failover)
	}
}

func TestServerLoadMultiCAFailoverConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yaml")
	doc := `
listen: 127.0.0.1:8443
data_dir: /var/lib/certwarden
acme:
  email: ops@example.com
  accept_tos: true
  default_ca: public
  cas:
    - name: public
      directory_url: https://acme.example/directory
    - name: internal
      directory_url: https://internal.example/directory
  retry:
    max_attempts: 5
    initial_backoff: 3s
    max_backoff: 45s
    multiplier: 1.5
    jitter: 0.1
  failover:
    fallback_cas: [internal]
    failure_threshold: 2
    cooldown: 90s
`
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg, err := LoadServer(path)
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if cfg.ACME.DefaultCA != "public" {
		t.Fatalf("default_ca = %q", cfg.ACME.DefaultCA)
	}
	if len(cfg.ACME.Failover.FallbackCAs) != 1 || cfg.ACME.Failover.FallbackCAs[0] != "internal" {
		t.Fatalf("fallback_cas = %v", cfg.ACME.Failover.FallbackCAs)
	}
	if cfg.ACME.Retry.MaxAttempts != 5 || cfg.ACME.Retry.Multiplier != 1.5 {
		t.Fatalf("retry = %+v", cfg.ACME.Retry)
	}
	if cfg.ACME.Failover.FailureThreshold != 2 || cfg.ACME.Failover.Cooldown != "90s" {
		t.Fatalf("failover = %+v", cfg.ACME.Failover)
	}
}

func TestServerValidateRejectsBadCABindings(t *testing.T) {
	base := ServerConfig{
		DataDir: "/var/lib/certwarden",
		ACME: ACMEConfig{
			Email:     "ops@example.com",
			AcceptTOS: true,
			CAs: []CAConfig{
				{Name: "public", DirectoryURL: "https://acme.example/directory"},
				{Name: "internal", DirectoryURL: "https://internal.example/directory"},
			},
		},
	}
	base.applyDefaults()

	unknownDefault := base
	unknownDefault.ACME.DefaultCA = "missing"
	if err := unknownDefault.Validate(); err == nil {
		t.Fatal("Validate accepted an unknown default_ca")
	}

	unknownFallback := base
	unknownFallback.ACME.Failover.FallbackCAs = []string{"missing"}
	if err := unknownFallback.Validate(); err == nil {
		t.Fatal("Validate accepted an unknown fallback_cas entry")
	}

	duplicateFallback := base
	duplicateFallback.ACME.Failover.FallbackCAs = []string{"internal", "internal"}
	if err := duplicateFallback.Validate(); err == nil {
		t.Fatal("Validate accepted duplicate fallback_cas entries")
	}

	badRetry := base
	badRetry.ACME.Retry.MaxAttempts = 0
	if err := badRetry.Validate(); err == nil {
		t.Fatal("Validate accepted max_attempts=0")
	}

	badJitter := base
	badJitter.ACME.Retry.Jitter = 2
	if err := badJitter.Validate(); err == nil {
		t.Fatal("Validate accepted jitter > 1")
	}
}

func TestExampleServerConfigLoads(t *testing.T) {
	path := filepath.Join("..", "..", "deploy", "examples", "server.yaml")
	cfg, err := LoadServer(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	if cfg.ACME.DefaultCA == "" {
		t.Fatal("example server.yaml has no default_ca")
	}
}

func TestParseDurationPositiveOnly(t *testing.T) {
	if _, err := ParseDuration("2s", "test"); err != nil {
		t.Fatalf("ParseDuration: %v", err)
	}
	if d, _ := ParseDuration("1500ms", "test"); d != 1500*time.Millisecond {
		t.Fatalf("duration = %v", d)
	}
}
