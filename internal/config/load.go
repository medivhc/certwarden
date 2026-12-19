package config

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Defaults applied by LoadServer before validation.
const (
	DefaultListen        = "127.0.0.1:8443"
	DefaultDataDir       = "/var/lib/certwarden"
	DefaultTokenTTL      = 15 * time.Minute
	DefaultRefreshTTL    = 30 * 24 * time.Hour
	DefaultEnrollTTL     = 24 * time.Hour
	DefaultRequestSkew   = 2 * time.Minute
	DefaultCheckInterval = 5 * time.Minute
)

// LoadServer reads and validates a server configuration file.
func LoadServer(path string) (*ServerConfig, error) {
	var cfg ServerConfig
	if err := decodeYAML(path, &cfg); err != nil {
		return nil, err
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config: %s: %w", path, err)
	}
	return &cfg, nil
}

// LoadAgent reads and validates an agent configuration file.
func LoadAgent(path string) (*AgentConfig, error) {
	var cfg AgentConfig
	if err := decodeYAML(path, &cfg); err != nil {
		return nil, err
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config: %s: %w", path, err)
	}
	return &cfg, nil
}

func decodeYAML(path string, out any) error {
	// #nosec G304 -- path is an operator-configured or server-managed location
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("config: %s: %w", path, err)
	}
	defer f.Close()
	dec := yaml.NewDecoder(io.LimitReader(f, 1<<20))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("config: parse %s: %w", path, err)
	}
	return nil
}

func (c *ServerConfig) applyDefaults() {
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if c.DataDir == "" {
		c.DataDir = DefaultDataDir
	}
	if c.BackupDir == "" {
		c.BackupDir = filepath.Join(c.DataDir, "backups")
	}
	if c.AdminSocket == "" {
		c.AdminSocket = filepath.Join(c.DataDir, "admin.sock")
	}
	if c.TLS.MinVersion == "" {
		c.TLS.MinVersion = "1.3"
	}
	if c.ACME.Challenge == "" {
		c.ACME.Challenge = "dns-01"
	}
	if c.ACME.KeyType == "" {
		c.ACME.KeyType = "ecdsa-p256"
	}
	if c.ACME.HTTP01Interface == "" {
		c.ACME.HTTP01Interface = "0.0.0.0"
	}
	if c.ACME.HTTP01Port == "" {
		c.ACME.HTTP01Port = "80"
	}
	if c.ACME.DNSPropagationTimeout == "" {
		c.ACME.DNSPropagationTimeout = "120s"
	}
	if c.ACME.DNSPropagationInterval == "" {
		c.ACME.DNSPropagationInterval = "2s"
	}
	if c.ACME.Retry.MaxAttempts == 0 {
		c.ACME.Retry.MaxAttempts = 3
	}
	if c.ACME.Retry.InitialBackoff == "" {
		c.ACME.Retry.InitialBackoff = "2s"
	}
	if c.ACME.Retry.MaxBackoff == "" {
		c.ACME.Retry.MaxBackoff = "30s"
	}
	if c.ACME.Retry.Multiplier == 0 {
		c.ACME.Retry.Multiplier = 2
	}
	if c.ACME.Retry.Jitter == 0 {
		c.ACME.Retry.Jitter = 0.2
	}
	if c.ACME.Failover.FailureThreshold == 0 {
		c.ACME.Failover.FailureThreshold = 3
	}
	if c.ACME.Failover.Cooldown == "" {
		c.ACME.Failover.Cooldown = "5m"
	}
	if c.Renewal.Before == "" {
		c.Renewal.Before = "720h"
	}
	if c.Renewal.CheckInterval == "" {
		c.Renewal.CheckInterval = "5m"
	}
	if c.Renewal.Concurrency == 0 {
		c.Renewal.Concurrency = 8
	}
	if c.Distribution.TokenTTL == "" {
		c.Distribution.TokenTTL = "15m"
	}
	if c.Distribution.RefreshTTL == "" {
		c.Distribution.RefreshTTL = "720h"
	}
	if c.Distribution.EnrollTTL == "" {
		c.Distribution.EnrollTTL = "24h"
	}
	if c.Distribution.RequestSignatureSkew == "" {
		c.Distribution.RequestSignatureSkew = "120s"
	}
	if c.Dashboard.RefreshInterval == "" {
		c.Dashboard.RefreshInterval = "60s"
	}
	if c.Dashboard.Thresholds.Warning == "" {
		c.Dashboard.Thresholds.Warning = "720h"
	}
	if c.Dashboard.Thresholds.Critical == "" {
		c.Dashboard.Thresholds.Critical = "168h"
	}
}

func (c *AgentConfig) applyDefaults() {
	if c.AgentName == "" {
		if host, err := os.Hostname(); err == nil {
			c.AgentName = host
		}
	}
	if c.StateDir == "" {
		c.StateDir = DefaultAgentStateDir()
	}
	if c.OutputDir == "" {
		c.OutputDir = DefaultAgentOutputDir()
	}
	if c.CheckInterval == "" {
		c.CheckInterval = "6h"
	}
	if c.Jitter == "" {
		c.Jitter = "10m"
	}
	if c.RenewBefore == "" {
		c.RenewBefore = "720h"
	}
	if c.HTTPTimeout == "" {
		c.HTTPTimeout = "30s"
	}
	if c.Files.KeyMode == "" {
		c.Files.KeyMode = "0600"
	}
	if c.Files.CertMode == "" {
		c.Files.CertMode = "0644"
	}
	if c.Files.KeepVersions == 0 {
		c.Files.KeepVersions = 2
	}
}

// Validate checks required fields, secret-source rules, and production safety
// constraints.
func (c *ServerConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("server config is nil")
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return fmt.Errorf("listen %q: %w", c.Listen, err)
	}
	if c.PublicURL != "" {
		u, err := url.Parse(c.PublicURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("public_url %q is not an absolute URL", c.PublicURL)
		}
		if u.Scheme != "https" && !isLocalHost(u.Hostname()) {
			return fmt.Errorf("public_url %q must use https outside localhost", c.PublicURL)
		}
	}
	if c.DataDir == "" {
		return fmt.Errorf("data_dir is required")
	}
	if !filepath.IsAbs(c.DataDir) {
		return fmt.Errorf("data_dir %q must be absolute", c.DataDir)
	}
	if c.BackupDir == "" {
		return fmt.Errorf("backup_dir is required")
	}
	if !filepath.IsAbs(c.BackupDir) {
		return fmt.Errorf("backup_dir %q must be absolute", c.BackupDir)
	}
	if c.AdminSocket == "" {
		return fmt.Errorf("admin_socket is required")
	}
	if !filepath.IsAbs(c.AdminSocket) {
		return fmt.Errorf("admin_socket %q must be absolute", c.AdminSocket)
	}
	if !c.Distribution.EncryptBundlesEnabled() {
		return fmt.Errorf("distribution.encrypt_bundles=false is not supported: agent bundles always seal the private key")
	}
	if (c.TLS.CertFile == "") != (c.TLS.KeyFile == "") {
		return fmt.Errorf("tls.cert_file and tls.key_file must be set together")
	}
	switch c.TLS.MinVersion {
	case "", "1.2", "1.3":
	default:
		return fmt.Errorf("tls.min_version %q must be 1.2 or 1.3", c.TLS.MinVersion)
	}
	switch strings.ToLower(c.ACME.Challenge) {
	case "dns-01", "http-01":
	default:
		return fmt.Errorf("acme.challenge %q must be dns-01 or http-01", c.ACME.Challenge)
	}
	switch c.ACME.KeyType {
	case "ecdsa-p256", "rsa-2048", "rsa-4096":
	default:
		return fmt.Errorf("acme.key_type %q is not supported", c.ACME.KeyType)
	}
	if c.ACME.HTTP01Port != "" {
		port, err := strconv.Atoi(c.ACME.HTTP01Port)
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("acme.http01_port %q is not a valid port", c.ACME.HTTP01Port)
		}
	}
	for field, value := range map[string]string{
		"acme.dns_propagation_timeout":  c.ACME.DNSPropagationTimeout,
		"acme.dns_propagation_interval": c.ACME.DNSPropagationInterval,
	} {
		if value != "" {
			if err := positiveDuration(value, field); err != nil {
				return err
			}
		}
	}
	if len(c.ACME.CAs) > 0 {
		if strings.TrimSpace(c.ACME.Email) == "" {
			return fmt.Errorf("acme.email is required when acme.cas is configured")
		}
		if !c.ACME.AcceptTOS {
			return fmt.Errorf("acme.accept_tos must be true when acme.cas is configured")
		}
	}
	seenCA := map[string]bool{}
	for _, ca := range c.ACME.CAs {
		if ca.Name == "" {
			return fmt.Errorf("acme.cas: name is required")
		}
		if seenCA[ca.Name] {
			return fmt.Errorf("acme.cas: duplicate name %q", ca.Name)
		}
		seenCA[ca.Name] = true
		if ca.DirectoryURL == "" {
			return fmt.Errorf("acme.cas[%s]: directory_url is required", ca.Name)
		}
		if u, err := url.Parse(ca.DirectoryURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("acme.cas[%s]: directory_url must be an https URL", ca.Name)
		}
		if (ca.EABKID == "") != (ca.EABHMACFile == "") {
			return fmt.Errorf("acme.cas[%s]: eab_kid and eab_hmac_file must be set together", ca.Name)
		}
	}
	if c.ACME.DefaultCA != "" && !seenCA[c.ACME.DefaultCA] {
		return fmt.Errorf("acme.default_ca %q is not configured", c.ACME.DefaultCA)
	}
	seenFallback := map[string]bool{}
	for _, name := range c.ACME.Failover.FallbackCAs {
		if name == "" {
			return fmt.Errorf("acme.failover.fallback_cas: empty name")
		}
		if !seenCA[name] {
			return fmt.Errorf("acme.failover.fallback_cas: %q is not configured", name)
		}
		if seenFallback[name] {
			return fmt.Errorf("acme.failover.fallback_cas: duplicate %q", name)
		}
		seenFallback[name] = true
	}
	if c.ACME.Retry.MaxAttempts < 1 {
		return fmt.Errorf("acme.retry.max_attempts must be at least 1")
	}
	for field, value := range map[string]string{
		"acme.retry.initial_backoff": c.ACME.Retry.InitialBackoff,
		"acme.retry.max_backoff":     c.ACME.Retry.MaxBackoff,
		"acme.failover.cooldown":     c.ACME.Failover.Cooldown,
	} {
		if value != "" {
			if err := positiveDuration(value, field); err != nil {
				return err
			}
		}
	}
	if c.ACME.Retry.Multiplier < 1 {
		return fmt.Errorf("acme.retry.multiplier must be at least 1")
	}
	if c.ACME.Retry.Jitter < 0 || c.ACME.Retry.Jitter > 1 {
		return fmt.Errorf("acme.retry.jitter must be between 0 and 1")
	}
	if c.ACME.Failover.FailureThreshold < 0 {
		return fmt.Errorf("acme.failover.failure_threshold must not be negative")
	}
	for name, provider := range c.DNS.Providers {
		if name == "" {
			return fmt.Errorf("dns.providers: empty provider name")
		}
		switch provider.Type {
		case "manual", "cloudflare", "rfc2136", "acmedns", "exec":
		default:
			return fmt.Errorf("dns.providers[%s]: unsupported type %q", name, provider.Type)
		}
		if provider.Timeout != "" {
			if err := positiveDuration(provider.Timeout, "dns.providers["+name+"].timeout"); err != nil {
				return err
			}
		}
	}
	if c.DNS.DefaultProvider != "" {
		if _, ok := c.DNS.Providers[c.DNS.DefaultProvider]; !ok {
			return fmt.Errorf("dns.default_provider %q is not configured", c.DNS.DefaultProvider)
		}
	}
	for field, value := range map[string]string{
		"renewal.before":                      c.Renewal.Before,
		"renewal.check_interval":              c.Renewal.CheckInterval,
		"distribution.token_ttl":              c.Distribution.TokenTTL,
		"distribution.refresh_ttl":            c.Distribution.RefreshTTL,
		"distribution.enroll_ttl":             c.Distribution.EnrollTTL,
		"distribution.request_signature_skew": c.Distribution.RequestSignatureSkew,
	} {
		if err := positiveDuration(value, field); err != nil {
			return err
		}
	}
	for _, value := range c.Renewal.RetryBackoff {
		if err := positiveDuration(value, "renewal.retry_backoff"); err != nil {
			return err
		}
	}
	if c.Renewal.Concurrency < 1 || c.Renewal.Concurrency > 64 {
		return fmt.Errorf("renewal.concurrency must be between 1 and 64")
	}
	if c.Dashboard.Enabled {
		if err := positiveDuration(c.Dashboard.RefreshInterval, "dashboard.refresh_interval"); err != nil {
			return err
		}
		if err := positiveDuration(c.Dashboard.Thresholds.Warning, "dashboard.thresholds.warning"); err != nil {
			return err
		}
		if err := positiveDuration(c.Dashboard.Thresholds.Critical, "dashboard.thresholds.critical"); err != nil {
			return err
		}
		warning, _ := time.ParseDuration(c.Dashboard.Thresholds.Warning)
		critical, _ := time.ParseDuration(c.Dashboard.Thresholds.Critical)
		if critical > warning {
			return fmt.Errorf("dashboard.thresholds.critical must not exceed warning")
		}
		switch c.Dashboard.Publish.Mode {
		case "", "dir", "nexus-page-dir":
		default:
			return fmt.Errorf("dashboard.publish.mode %q is not supported", c.Dashboard.Publish.Mode)
		}
		if c.Dashboard.Publish.Dir == "" {
			return fmt.Errorf("dashboard.publish.dir is required when dashboard.enabled is true")
		}
		if c.Dashboard.Publish.Mode == "nexus-page-dir" && c.Dashboard.Publish.Anchor == "" {
			return fmt.Errorf("dashboard.publish.anchor is required for mode nexus-page-dir")
		}
		if c.Dashboard.Publish.CommitTimeout != "" {
			if err := positiveDuration(c.Dashboard.Publish.CommitTimeout, "dashboard.publish.commit_timeout"); err != nil {
				return err
			}
		}
	}
	if err := c.Alerts.Validate(); err != nil {
		return err
	}
	return nil
}

// Validate checks required fields and safety constraints.
func (c *AgentConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("agent config is nil")
	}
	if c.ServerURL == "" {
		return fmt.Errorf("server_url is required")
	}
	for field, raw := range map[string]string{"server_url": c.ServerURL, "fallback_url": c.FallbackURL} {
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("%s %q is not an absolute URL", field, raw)
		}
		if u.Scheme != "https" && !isLocalHost(u.Hostname()) {
			return fmt.Errorf("%s %q must use https outside localhost", field, raw)
		}
	}
	if c.StateDir == "" || c.OutputDir == "" {
		return fmt.Errorf("state_dir and output_dir are required")
	}
	if !filepath.IsAbs(c.StateDir) {
		return fmt.Errorf("state_dir %q must be absolute", c.StateDir)
	}
	if !filepath.IsAbs(c.OutputDir) {
		return fmt.Errorf("output_dir %q must be absolute", c.OutputDir)
	}
	for field, value := range map[string]string{
		"check_interval": c.CheckInterval,
		"jitter":         c.Jitter,
		"renew_before":   c.RenewBefore,
		"http_timeout":   c.HTTPTimeout,
	} {
		if err := positiveDuration(value, field); err != nil {
			return err
		}
	}
	for field, raw := range map[string]string{"files.key_mode": c.Files.KeyMode, "files.cert_mode": c.Files.CertMode} {
		mode, err := strconv.ParseUint(strings.TrimPrefix(raw, "0o"), 8, 32)
		if err != nil {
			return fmt.Errorf("%s %q is not an octal file mode", field, raw)
		}
		if mode > 0o777 {
			return fmt.Errorf("%s %q is out of range", field, raw)
		}
		switch field {
		case "files.key_mode":
			// The private key must stay owner-only even when the output
			// directory is readable by a web server.
			if mode&0o077 != 0 {
				return fmt.Errorf("%s %q must be owner-only (0600 or stricter)", field, raw)
			}
		case "files.cert_mode":
			// Certificates are public, but nobody outside the owner may be
			// able to replace them in place.
			if mode&0o022 != 0 {
				return fmt.Errorf("%s %q must not be group/other writable", field, raw)
			}
		}
	}
	if c.Files.KeepVersions < 1 {
		return fmt.Errorf("files.keep_versions must be at least 1")
	}
	for i, hook := range c.Hooks {
		if hook.Name == "" {
			return fmt.Errorf("hooks[%d]: name is required", i)
		}
		if len(hook.Command) == 0 {
			return fmt.Errorf("hooks[%s]: command is required", hook.Name)
		}
		if hook.Shell {
			return fmt.Errorf("hooks[%s]: shell execution is not supported", hook.Name)
		}
		if hook.Timeout != "" {
			if err := positiveDuration(hook.Timeout, "hooks["+hook.Name+"].timeout"); err != nil {
				return err
			}
		}
		for _, event := range hook.On {
			switch event {
			case "validate", "issued", "renewed", "changed", "unchanged", "rollback":
			default:
				return fmt.Errorf("hooks[%s]: unsupported event %q", hook.Name, event)
			}
		}
	}
	return nil
}

func positiveDuration(value, field string) error {
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return fmt.Errorf("%s %q: %w", field, value, err)
	}
	if d <= 0 {
		return fmt.Errorf("%s %q must be positive", field, value)
	}
	return nil
}

// ParseDuration is a small helper shared by server and agent startup paths.
func ParseDuration(value, field string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s %q: %w", field, value, err)
	}
	return d, nil
}

func isLocalHost(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified())
}

// Redact returns a copy of the configuration with secret-bearing fields
// replaced. It exists so startup diagnostics never print credentials.
func (c ServerConfig) Redact() ServerConfig {
	out := c
	if out.ACME.Email != "" {
		out.ACME.Email = "***"
	}
	for i := range out.ACME.CAs {
		if out.ACME.CAs[i].EABKID != "" {
			out.ACME.CAs[i].EABKID = "***"
		}
	}
	providers := make(map[string]DNSProviderConfig, len(out.DNS.Providers))
	for name, p := range out.DNS.Providers {
		p.CredentialsFile = "***"
		providers[name] = p
	}
	out.DNS.Providers = providers
	if out.Alerts.WebhookURL != "" {
		out.Alerts.WebhookURL = "***"
	}
	if out.Alerts.SMTP.PasswordFile != "" {
		out.Alerts.SMTP.PasswordFile = "***"
	}
	if out.Alerts.SMTP.PasswordEnv != "" {
		out.Alerts.SMTP.PasswordEnv = "***"
	}
	return out
}

// MarshalServer renders a configuration as YAML. It is used by tests and
// diagnostics; it intentionally never writes secrets.
func MarshalServer(c ServerConfig) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(c.Redact()); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
