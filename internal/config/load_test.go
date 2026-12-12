package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func writeConfig(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestLoadServerMissingFileErrorIsReadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	_, err := LoadServer(path)
	if err == nil {
		t.Fatal("LoadServer(missing) = nil error")
	}
	msg := err.Error()
	if strings.Contains(msg, "open: open") {
		t.Fatalf("error duplicates the open prefix: %q", msg)
	}
	if !strings.Contains(msg, path) {
		t.Fatalf("error does not name the config path: %q", msg)
	}
}

func TestLoadAgentAppliesDefaults(t *testing.T) {
	path := writeConfig(t, "agent.yaml", `server_url: "https://warden.example.com"
state_dir: "/var/lib/certwarden-agent"
output_dir: "/etc/certwarden/certs"
`)
	cfg, err := LoadAgent(path)
	if err != nil {
		t.Fatalf("LoadAgent: %v", err)
	}
	if cfg.CheckInterval != "6h" || cfg.Jitter != "10m" || cfg.RenewBefore != "720h" {
		t.Fatalf("timing defaults = %q/%q/%q", cfg.CheckInterval, cfg.Jitter, cfg.RenewBefore)
	}
	if cfg.Files.KeyMode != "0600" || cfg.Files.CertMode != "0644" || cfg.Files.KeepVersions != 2 {
		t.Fatalf("file defaults = %+v", cfg.Files)
	}
	if cfg.AgentName == "" {
		t.Fatal("agent_name default was not populated from the hostname")
	}
}

func TestLoadAgentRejectsUnknownFields(t *testing.T) {
	path := writeConfig(t, "agent.yaml", `server_url: "https://warden.example.com"
state_dir: "/var/lib/certwarden-agent"
output_dir: "/etc/certwarden/certs"
mystery: true
`)
	if _, err := LoadAgent(path); err == nil {
		t.Fatal("unknown field was accepted")
	}
}

func TestLoadAgentRejectsInsecureURLAndShellHooks(t *testing.T) {
	insecure := writeConfig(t, "insecure.yaml", `server_url: "http://warden.example.com"
state_dir: "/var/lib/certwarden-agent"
output_dir: "/etc/certwarden/certs"
`)
	if _, err := LoadAgent(insecure); err == nil || !strings.Contains(err.Error(), "must use https") {
		t.Fatalf("insecure URL error = %v", err)
	}

	shell := writeConfig(t, "shell.yaml", `server_url: "https://warden.example.com"
state_dir: "/var/lib/certwarden-agent"
output_dir: "/etc/certwarden/certs"
hooks:
  - name: "reload"
    command: ["systemctl", "reload", "nginx"]
    shell: true
    on: ["renewed"]
`)
	if _, err := LoadAgent(shell); err == nil || !strings.Contains(err.Error(), "shell execution") {
		t.Fatalf("shell hook error = %v", err)
	}
}

func TestLoadServerAppliesDefaultsAndDerivesAdminSocket(t *testing.T) {
	dataDir := t.TempDir()
	path := writeConfig(t, "server.yaml", "data_dir: \""+dataDir+"\"\n")
	cfg, err := LoadServer(path)
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if cfg.Listen != DefaultListen {
		t.Fatalf("listen = %q, want %q", cfg.Listen, DefaultListen)
	}
	if cfg.AdminSocket != filepath.Join(dataDir, "admin.sock") {
		t.Fatalf("admin_socket = %q", cfg.AdminSocket)
	}
	if cfg.Distribution.TokenTTL != "15m" || cfg.Distribution.RefreshTTL != "720h" {
		t.Fatalf("distribution defaults = %+v", cfg.Distribution)
	}
	if cfg.TLS.MinVersion != "1.3" || cfg.ACME.Challenge != "dns-01" {
		t.Fatalf("tls/acme defaults = %+v/%+v", cfg.TLS, cfg.ACME)
	}
}

func TestLoadServerRejectsUnknownFields(t *testing.T) {
	path := writeConfig(t, "server.yaml", "data_dir: \""+t.TempDir()+"\"\nextra: 1\n")
	if _, err := LoadServer(path); err == nil {
		t.Fatal("unknown field was accepted")
	}
}

func TestServerRedactAndMarshalDropSecrets(t *testing.T) {
	cfg := ServerConfig{
		Listen:  "127.0.0.1:8443",
		DataDir: "/var/lib/certwarden",
		DNS: DNSConfig{Providers: map[string]DNSProviderConfig{
			"cloudflare": {Type: "cloudflare", CredentialsFile: "/run/secrets/super-secret"},
		}},
		Alerts: AlertsConfig{WebhookURL: "https://hooks.example.com/secret"},
	}
	redacted := cfg.Redact()
	data, err := MarshalServer(redacted)
	if err != nil {
		t.Fatalf("MarshalServer: %v", err)
	}
	text := string(data)
	for _, secret := range []string{"super-secret", "hooks.example.com/secret"} {
		if strings.Contains(text, secret) {
			t.Fatalf("redacted config still contains %q:\n%s", secret, text)
		}
	}
	var roundTrip ServerConfig
	if err := yaml.Unmarshal(data, &roundTrip); err != nil {
		t.Fatalf("unmarshal redacted config: %v", err)
	}
}
