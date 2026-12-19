// Package config loads and validates server and agent YAML configuration.
// Secrets are never stored in the YAML itself; only file paths or environment
// variable names are accepted.
package config

import "github.com/medivhc/certwarden/internal/alerts"

// ServerConfig mirrors /etc/certwarden/server.yaml in docs/DESIGN.md §4.2.
type ServerConfig struct {
	Listen       string             `yaml:"listen"`
	PublicURL    string             `yaml:"public_url"`
	DataDir      string             `yaml:"data_dir"`
	BackupDir    string             `yaml:"backup_dir"`
	AdminSocket  string             `yaml:"admin_socket"`
	TLS          ServerTLSConfig    `yaml:"tls"`
	ACME         ACMEConfig         `yaml:"acme"`
	DNS          DNSConfig          `yaml:"dns"`
	Renewal      RenewalConfig      `yaml:"renewal"`
	Distribution DistributionConfig `yaml:"distribution"`
	Dashboard    DashboardConfig    `yaml:"dashboard"`
	Alerts       AlertsConfig       `yaml:"alerts"`
}

// ServerTLSConfig configures the server listener. TLS termination normally
// happens in Caddy/nginx, but the server can also listen directly.
type ServerTLSConfig struct {
	CertFile   string `yaml:"cert_file"`
	KeyFile    string `yaml:"key_file"`
	MinVersion string `yaml:"min_version"`
}

// ACMEConfig configures the ACME account and default challenge behavior.
type ACMEConfig struct {
	Email     string     `yaml:"email"`
	Challenge string     `yaml:"challenge"`
	KeyType   string     `yaml:"key_type"`
	AcceptTOS bool       `yaml:"accept_tos"`
	CAs       []CAConfig `yaml:"cas"`
	// DefaultCA selects the CA used when an order does not name an account.
	// Defaults to the first entry in cas.
	DefaultCA string `yaml:"default_ca"`
	// Retry controls same-CA retries for transient ACME failures.
	Retry ACMERetryConfig `yaml:"retry"`
	// Failover lists ordered fallback CAs and circuit-breaker settings.
	Failover ACMEFailoverConfig `yaml:"failover"`
	// HTTP01Interface and HTTP01Port bound the temporary challenge listener
	// used by http-01 orders and renewals.
	HTTP01Interface string `yaml:"http01_interface"`
	HTTP01Port      string `yaml:"http01_port"`
	// DNS propagation timing applies to dns-01 orders. lego polls the
	// authoritative name servers until the TXT record is visible.
	DNSPropagationTimeout  string `yaml:"dns_propagation_timeout"`
	DNSPropagationInterval string `yaml:"dns_propagation_interval"`
	// SkipDNSPropagationCheck disables lego's propagation wait. It is intended
	// for local test CAs only; production configuration must leave it false.
	SkipDNSPropagationCheck bool `yaml:"skip_dns_propagation_check"`
	// CAFile is an optional PEM bundle trusted for the ACME directory
	// connection and for validating issued chains. Use it with private CAs and
	// local test CAs such as Pebble; public CAs use the system trust store.
	CAFile string `yaml:"ca_file"`
}

// CAConfig describes one ACME certificate authority.
type CAConfig struct {
	Name           string `yaml:"name"`
	DirectoryURL   string `yaml:"directory_url"`
	EABKID         string `yaml:"eab_kid"`
	EABHMACFile    string `yaml:"eab_hmac_file"`
	PreferredChain string `yaml:"preferred_chain"`
	Profile        string `yaml:"profile"`
}

// ACMERetryConfig controls same-CA retries. Zero values use safe defaults:
// one attempt, 2s initial backoff, 30s cap, multiplier 2, jitter 0.2.
type ACMERetryConfig struct {
	MaxAttempts    int     `yaml:"max_attempts"`
	InitialBackoff string  `yaml:"initial_backoff"`
	MaxBackoff     string  `yaml:"max_backoff"`
	Multiplier     float64 `yaml:"multiplier"`
	Jitter         float64 `yaml:"jitter"`
}

// ACMEFailoverConfig enables ordered CA fallback and a per-CA circuit breaker.
type ACMEFailoverConfig struct {
	FallbackCAs      []string `yaml:"fallback_cas"`
	FailureThreshold int      `yaml:"failure_threshold"`
	Cooldown         string   `yaml:"cooldown"`
}

// DNSConfig lists configured DNS providers.
type DNSConfig struct {
	DefaultProvider string                       `yaml:"default_provider"`
	Providers       map[string]DNSProviderConfig `yaml:"providers"`
}

// DNSProviderConfig is one provider entry. Its type selects the implementation
// in internal/dns.
type DNSProviderConfig struct {
	Type            string `yaml:"type"`
	Zone            string `yaml:"zone"`
	CredentialsFile string `yaml:"credentials_file"`
	Timeout         string `yaml:"timeout"`
}

// RenewalConfig controls the renewal scheduler.
type RenewalConfig struct {
	Before        string   `yaml:"before"`
	CheckInterval string   `yaml:"check_interval"`
	RetryBackoff  []string `yaml:"retry_backoff"`
	// Concurrency bounds parallel renewals inside one ProcessDue batch.
	Concurrency int  `yaml:"concurrency"`
	ARI         bool `yaml:"ari"`
}

// DistributionConfig controls token lifetimes and bundle delivery.
type DistributionConfig struct {
	TokenTTL             string `yaml:"token_ttl"`
	RefreshTTL           string `yaml:"refresh_ttl"`
	EnrollTTL            string `yaml:"enroll_ttl"`
	EncryptBundles       *bool  `yaml:"encrypt_bundles"`
	RequestSignatureSkew string `yaml:"request_signature_skew"`
}

// EncryptBundlesEnabled reports whether sealed bundle delivery is enabled.
// Omitting the field defaults to true; explicit false is rejected by
// Validate because agent bundles always carry a sealed private key.
func (c DistributionConfig) EncryptBundlesEnabled() bool {
	return c.EncryptBundles == nil || *c.EncryptBundles
}

// DashboardConfig controls snapshot generation and publication.
type DashboardConfig struct {
	Enabled         bool            `yaml:"enabled"`
	RefreshInterval string          `yaml:"refresh_interval"`
	Thresholds      ThresholdConfig `yaml:"thresholds"`
	Publish         PublishConfig   `yaml:"publish"`
	// RedactDomains replaces certificate primary domains and SANs in the
	// published snapshot with stable, unsalted SHA-256 hashes.
	RedactDomains bool `yaml:"redact_domains"`
}

// ThresholdConfig sets warning/critical expiry thresholds.
type ThresholdConfig struct {
	Warning  string `yaml:"warning"`
	Critical string `yaml:"critical"`
}

// PublishConfig selects where dashboard files are written.
type PublishConfig struct {
	Mode          string   `yaml:"mode"`
	Dir           string   `yaml:"dir"`
	Anchor        string   `yaml:"anchor"`
	CommitCommand []string `yaml:"commit_command"`
	CommitTimeout string   `yaml:"commit_timeout"`
}

// AlertsConfig configures the expiry rule ladder and notification channels.
//
// Rules may be supplied inline or, preferably, loaded from RulesFile so the
// ladder is reviewed and versioned on disk. Repeated failures for the same
// certificate are suppressed for MinInterval.
type AlertsConfig struct {
	WebhookURL       string            `yaml:"webhook_url"`
	Webhooks         []WebhookConfig   `yaml:"webhooks"`
	RulesFile        string            `yaml:"rules_file"`
	Rules            []alerts.Rule     `yaml:"rules"`
	MinInterval      string            `yaml:"min_interval"`
	RepeatInterval   string            `yaml:"repeat_interval"`
	ThrottleInterval string            `yaml:"throttle_interval"`
	MaxPerInterval   int               `yaml:"max_per_interval"`
	Retention        string            `yaml:"retention"`
	TitleTemplate    string            `yaml:"title_template"`
	MessageTemplate  string            `yaml:"message_template"`
	Timeout          string            `yaml:"timeout"`
	MaxRetries       int               `yaml:"max_retries"`
	QueueSize        int               `yaml:"queue_size"`
	Headers          map[string]string `yaml:"headers"`
	SMTP             SMTPConfig        `yaml:"smtp"`
}

// WebhookConfig is one named webhook channel. webhooks[] extends the legacy
// single webhook_url/headers pair with per-channel formats and event filters.
type WebhookConfig struct {
	Name    string            `yaml:"name"`
	URL     string            `yaml:"url"`
	Format  string            `yaml:"format"`
	Headers map[string]string `yaml:"headers"`
	Events  []string          `yaml:"events"`
}

// SMTPConfig configures the optional email notification channel. The password
// is read from PasswordFile or PasswordEnv; it is never accepted inline.
type SMTPConfig struct {
	Enabled       bool     `yaml:"enabled"`
	Host          string   `yaml:"host"`
	Port          int      `yaml:"port"`
	Username      string   `yaml:"username"`
	PasswordFile  string   `yaml:"password_file"`
	PasswordEnv   string   `yaml:"password_env"`
	From          string   `yaml:"from"`
	To            []string `yaml:"to"`
	TLS           string   `yaml:"tls"`
	SubjectPrefix string   `yaml:"subject_prefix"`
	Timeout       string   `yaml:"timeout"`
	QueueSize     int      `yaml:"queue_size"`
}

// AgentConfig mirrors /etc/certwarden/agent.yaml in docs/DESIGN.md §7.2.
type AgentConfig struct {
	ServerURL     string          `yaml:"server_url"`
	FallbackURL   string          `yaml:"fallback_url"`
	AgentName     string          `yaml:"agent_name"`
	StateDir      string          `yaml:"state_dir"`
	OutputDir     string          `yaml:"output_dir"`
	CheckInterval string          `yaml:"check_interval"`
	Jitter        string          `yaml:"jitter"`
	RenewBefore   string          `yaml:"renew_before"`
	HTTPTimeout   string          `yaml:"http_timeout"`
	TLS           ClientTLSConfig `yaml:"tls"`
	Nexus         NexusConfig     `yaml:"nexus"`
	Manage        []string        `yaml:"manage"`
	Files         FilesConfig     `yaml:"files"`
	Hooks         []HookConfig    `yaml:"hooks"`
	// HooksDisabled turns off every validate/reload hook. It is primarily for
	// Android/Termux installs that have no service manager to reload.
	HooksDisabled bool `yaml:"hooks_disabled"`
}

// ClientTLSConfig configures agent-side TLS verification.
type ClientTLSConfig struct {
	CAFile     string `yaml:"ca_file"`
	ServerName string `yaml:"server_name"`
	PinSHA256  string `yaml:"pin_sha256"`
}

// NexusConfig controls optional Nexus-aware transport behavior.
type NexusConfig struct {
	Enabled        bool   `yaml:"enabled"`
	ExpectedNodeID string `yaml:"expected_node_id"`
	UseHTTPProxy   bool   `yaml:"use_http_proxy"`
	ProxyURL       string `yaml:"proxy_url"`
}

// FilesConfig controls installed certificate file permissions.
type FilesConfig struct {
	KeyMode      string `yaml:"key_mode"`
	CertMode     string `yaml:"cert_mode"`
	Owner        string `yaml:"owner"`
	KeepVersions int    `yaml:"keep_versions"`
}

// HookConfig is a local, argv-only command executed around installation.
type HookConfig struct {
	Name    string   `yaml:"name"`
	Command []string `yaml:"command"`
	Timeout string   `yaml:"timeout"`
	On      []string `yaml:"on"`
	Shell   bool     `yaml:"shell"`
}
