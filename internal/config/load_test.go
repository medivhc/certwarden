package config

import (
	"fmt"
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

// agentYAML builds a platform-independent agent config. Absolute Unix paths
// such as /var/lib are not absolute on Windows, so tests must use temp dirs.
func agentYAML(t *testing.T, serverURL, extra string) string {
	t.Helper()
	return fmt.Sprintf("server_url: %q\nstate_dir: %q\noutput_dir: %q\n%s",
		serverURL,
		filepath.Join(t.TempDir(), "state"),
		filepath.Join(t.TempDir(), "certs"),
		extra)
}

func TestLoadAgentAppliesDefaults(t *testing.T) {
	path := writeConfig(t, "agent.yaml", agentYAML(t, "https://warden.example.com", ""))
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

func TestLoadAgentRejectsUnsafeFileModes(t *testing.T) {
	cases := []struct {
		name  string
		extra string
		want  string
	}{
		{"world-readable key", "files:\n  key_mode: \"0644\"\n", "owner-only"},
		{"group-readable key", "files:\n  key_mode: \"0640\"\n", "owner-only"},
		{"world-writable cert", "files:\n  cert_mode: \"0666\"\n", "group/other writable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeConfig(t, "agent.yaml", agentYAML(t, "https://warden.example.com", tc.extra))
			if _, err := LoadAgent(path); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadAgent error = %v, want %q", err, tc.want)
			}
		})
	}
	safe := writeConfig(t, "agent.yaml", agentYAML(t, "https://warden.example.com", "files:\n  key_mode: \"0600\"\n  cert_mode: \"0644\"\n"))
	if _, err := LoadAgent(safe); err != nil {
		t.Fatalf("safe file modes were rejected: %v", err)
	}
}

func TestLoadServerRejectsUnencryptedBundles(t *testing.T) {
	dataDir := t.TempDir()
	path := writeConfig(t, "server.yaml", fmt.Sprintf("data_dir: %q\ndistribution:\n  encrypt_bundles: false\n", dataDir))
	if _, err := LoadServer(path); err == nil || !strings.Contains(err.Error(), "encrypt_bundles") {
		t.Fatalf("LoadServer error = %v, want encrypt_bundles rejection", err)
	}
}

func TestLoadServerDefaultsEncryptBundlesOn(t *testing.T) {
	dataDir := t.TempDir()
	path := writeConfig(t, "server.yaml", fmt.Sprintf("data_dir: %q\n", dataDir))
	cfg, err := LoadServer(path)
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if !cfg.Distribution.EncryptBundlesEnabled() {
		t.Fatal("omitting encrypt_bundles did not default to enabled")
	}
}

func TestLoadAgentHooksDisabled(t *testing.T) {
	path := writeConfig(t, "agent.yaml", agentYAML(t, "https://warden.example.com", "hooks_disabled: true\n"))
	cfg, err := LoadAgent(path)
	if err != nil {
		t.Fatalf("LoadAgent: %v", err)
	}
	if !cfg.HooksDisabled {
		t.Fatal("hooks_disabled was not applied")
	}
}

func TestLoadAgentRejectsUnknownFields(t *testing.T) {
	path := writeConfig(t, "agent.yaml", agentYAML(t, "https://warden.example.com", "mystery: true\n"))
	if _, err := LoadAgent(path); err == nil {
		t.Fatal("unknown field was accepted")
	}
}

func TestLoadAgentRejectsInsecureURLAndShellHooks(t *testing.T) {
	insecure := writeConfig(t, "insecure.yaml", agentYAML(t, "http://warden.example.com", ""))
	if _, err := LoadAgent(insecure); err == nil || !strings.Contains(err.Error(), "must use https") {
		t.Fatalf("insecure URL error = %v", err)
	}

	shell := writeConfig(t, "shell.yaml", agentYAML(t, "https://warden.example.com", `hooks:
  - name: "reload"
    command: ["systemctl", "reload", "nginx"]
    shell: true
    on: ["renewed"]
`))
	if _, err := LoadAgent(shell); err == nil || !strings.Contains(err.Error(), "shell execution") {
		t.Fatalf("shell hook error = %v", err)
	}
}

func TestLoadServerAppliesDefaultsAndDerivesAdminSocket(t *testing.T) {
	dataDir := t.TempDir()
	path := writeConfig(t, "server.yaml", fmt.Sprintf("data_dir: %q\n", dataDir))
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
	path := writeConfig(t, "server.yaml", fmt.Sprintf("data_dir: %q\nextra: 1\n", t.TempDir()))
	if _, err := LoadServer(path); err == nil {
		t.Fatal("unknown field was accepted")
	}
}

func TestRenewalConcurrencyDefaultAndValidation(t *testing.T) {
	path := writeConfig(t, "server.yaml", fmt.Sprintf("data_dir: %q\n", t.TempDir()))
	cfg, err := LoadServer(path)
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if cfg.Renewal.Concurrency != 8 {
		t.Fatalf("renewal.concurrency = %d, want 8", cfg.Renewal.Concurrency)
	}

	for _, value := range []int{-1, 65} {
		bad := writeConfig(t, "bad.yaml", fmt.Sprintf("data_dir: %q\nrenewal:\n  concurrency: %d\n", t.TempDir(), value))
		if _, err := LoadServer(bad); err == nil {
			t.Fatalf("LoadServer accepted renewal.concurrency=%d", value)
		}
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

func TestLoadServerDashboardPublishValidation(t *testing.T) {
	dataDir := t.TempDir()
	base := func(extra string) string {
		return writeConfig(t, "server.yaml", fmt.Sprintf("data_dir: %q\ndashboard:\n  enabled: true\n%s", dataDir, extra))
	}

	dirMode := base("  publish:\n    mode: \"dir\"\n    dir: \"/srv/dashboard\"\n")
	cfg, err := LoadServer(dirMode)
	if err != nil {
		t.Fatalf("dir publish config rejected: %v", err)
	}
	if cfg.Dashboard.Publish.Dir != "/srv/dashboard" {
		t.Fatalf("publish.dir = %q", cfg.Dashboard.Publish.Dir)
	}

	missingDir := base("  publish:\n    mode: \"dir\"\n")
	if _, err := LoadServer(missingDir); err == nil || !strings.Contains(err.Error(), "dashboard.publish.dir") {
		t.Fatalf("missing dir error = %v", err)
	}

	missingAnchor := base("  publish:\n    mode: \"nexus-page-dir\"\n    dir: \"/srv/nexus\"\n")
	if _, err := LoadServer(missingAnchor); err == nil || !strings.Contains(err.Error(), "anchor") {
		t.Fatalf("missing anchor error = %v", err)
	}

	withAnchor := base("  publish:\n    mode: \"nexus-page-dir\"\n    dir: \"/srv/nexus\"\n    anchor: \"team/certwarden\"\n    commit_command: [\"git\", \"commit\", \"-am\", \"dashboard\"]\n    commit_timeout: \"10s\"\n")
	if _, err := LoadServer(withAnchor); err != nil {
		t.Fatalf("nexus publish config rejected: %v", err)
	}

	badMode := base("  publish:\n    mode: \"rsync\"\n    dir: \"/srv/dashboard\"\n")
	if _, err := LoadServer(badMode); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("unsupported mode error = %v", err)
	}

	badThreshold := base("  publish:\n    mode: \"dir\"\n    dir: \"/srv/dashboard\"\n  thresholds: { warning: \"24h\", critical: \"48h\" }\n")
	if _, err := LoadServer(badThreshold); err == nil || !strings.Contains(err.Error(), "must not exceed") {
		t.Fatalf("threshold ordering error = %v", err)
	}
}

func TestLoadServerDashboardRedactDomains(t *testing.T) {
	dataDir := t.TempDir()
	base := fmt.Sprintf("data_dir: %q\ndashboard:\n  enabled: true\n  publish:\n    mode: \"dir\"\n    dir: \"/srv/dashboard\"\n", dataDir)
	cfg, err := LoadServer(writeConfig(t, "server.yaml", base))
	if err != nil {
		t.Fatalf("LoadServer default: %v", err)
	}
	if cfg.Dashboard.RedactDomains {
		t.Fatal("redact_domains defaulted to true")
	}
	cfg, err = LoadServer(writeConfig(t, "server.yaml", base+"  redact_domains: true\n"))
	if err != nil {
		t.Fatalf("LoadServer redact_domains: %v", err)
	}
	if !cfg.Dashboard.RedactDomains {
		t.Fatal("redact_domains: true was not loaded")
	}
}
