// Package dns provides the DNS-01 provider abstraction and the manual,
// Cloudflare, RFC2136, acme-dns, and exec implementations.
package dns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// ProviderKind is a DNS provider implementation name.
type ProviderKind string

const (
	ProviderManual     ProviderKind = "manual"
	ProviderCloudflare ProviderKind = "cloudflare"
	ProviderRFC2136    ProviderKind = "rfc2136"
	ProviderACMEDNS    ProviderKind = "acmedns"
	ProviderExec       ProviderKind = "exec"
)

// ProviderKinds is the closed list of supported DNS provider kinds.
var ProviderKinds = []ProviderKind{
	ProviderManual,
	ProviderCloudflare,
	ProviderRFC2136,
	ProviderACMEDNS,
	ProviderExec,
}

// ManagedConfig is the plaintext configuration persisted encrypted by the
// admin API for a DB-managed DNS provider. It is also the request schema for
// POST /v1/admin/providers; provider-specific credential fields are omitted by
// the provider implementation that does not use them.
type ManagedConfig struct {
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Zone          string   `json:"zone,omitempty"`
	Timeout       string   `json:"timeout,omitempty"`
	APIToken      string   `json:"api_token,omitempty"`
	APIEmail      string   `json:"api_email,omitempty"`
	APIKey        string   `json:"api_key,omitempty"`
	APIURL        string   `json:"api_url,omitempty"`
	Nameserver    string   `json:"nameserver,omitempty"`
	TSIGKeyName   string   `json:"tsig_key_name,omitempty"`
	TSIGSecret    string   `json:"tsig_secret,omitempty"`
	TSIGAlgorithm string   `json:"tsig_algorithm,omitempty"`
	TTL           int      `json:"ttl,omitempty"`
	Username      string   `json:"username,omitempty"`
	Password      string   `json:"password,omitempty"`
	Subdomain     string   `json:"subdomain,omitempty"`
	FullDomain    string   `json:"fulldomain,omitempty"`
	ServerURL     string   `json:"server_url,omitempty"`
	Present       []string `json:"present,omitempty"`
	Cleanup       []string `json:"cleanup,omitempty"`
}

// ProviderConfig is the resolved provider configuration.
type ProviderConfig struct {
	Name            string
	Kind            ProviderKind
	Zone            string
	CredentialsFile string
	// Credentials holds inline credentials in the same format as the provider's
	// credentials file. It takes precedence over CredentialsFile and is used for
	// DB-managed providers decrypted in memory so secrets never touch disk.
	Credentials []byte
	Timeout     time.Duration
	Options     map[string]string
}

// ManagedProviderConfig converts a decrypted/stored provider configuration
// into the runtime ProviderConfig. Credentials are serialized in memory to the
// provider's native credentials format; no temporary file is written.
func ManagedProviderConfig(cfg ManagedConfig) (ProviderConfig, error) {
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		return ProviderConfig{}, errors.New("dns: provider name is required")
	}
	kind := ProviderKind(strings.ToLower(strings.TrimSpace(cfg.Kind)))
	switch kind {
	case ProviderManual, ProviderCloudflare, ProviderRFC2136, ProviderACMEDNS, ProviderExec:
	default:
		return ProviderConfig{}, fmt.Errorf("dns: unsupported provider kind %q", cfg.Kind)
	}
	var timeout time.Duration
	if raw := strings.TrimSpace(cfg.Timeout); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			return ProviderConfig{}, fmt.Errorf("dns: provider %q: timeout must be a positive duration", name)
		}
		timeout = parsed
	}
	out := ProviderConfig{
		Name:    name,
		Kind:    kind,
		Zone:    strings.TrimSpace(cfg.Zone),
		Timeout: timeout,
	}
	switch kind {
	case ProviderManual:
		// Manual providers need no credentials.
	case ProviderCloudflare:
		values := []struct{ key, value string }{
			{"CF_API_TOKEN", cfg.APIToken},
			{"CF_API_EMAIL", cfg.APIEmail},
			{"CF_API_KEY", cfg.APIKey},
			{"CF_API_URL", cfg.APIURL},
		}
		var lines []string
		for _, item := range values {
			if strings.ContainsAny(item.value, "\r\n") {
				return ProviderConfig{}, fmt.Errorf("dns: cloudflare provider %q: %s must not contain newlines", name, strings.ToLower(item.key))
			}
			value := strings.TrimSpace(item.value)
			if value != "" {
				lines = append(lines, item.key+"="+value)
			}
		}
		out.Credentials = []byte(strings.Join(lines, "\n"))
	case ProviderRFC2136:
		if cfg.TTL < 0 || int64(cfg.TTL) > math.MaxUint32 {
			return ProviderConfig{}, fmt.Errorf("dns: rfc2136 provider %q: ttl is out of range", name)
		}
		raw, err := json.Marshal(rfc2136Credentials{
			Nameserver:    cfg.Nameserver,
			TSIGKeyName:   cfg.TSIGKeyName,
			TSIGSecret:    cfg.TSIGSecret,
			TSIGAlgorithm: cfg.TSIGAlgorithm,
			TTL:           uint32(cfg.TTL),
		})
		if err != nil {
			return ProviderConfig{}, fmt.Errorf("dns: encode rfc2136 credentials: %w", err)
		}
		out.Credentials = raw
	case ProviderACMEDNS:
		raw, err := json.Marshal(acmednsCredentials{
			Username:   cfg.Username,
			Password:   cfg.Password,
			Subdomain:  cfg.Subdomain,
			FullDomain: cfg.FullDomain,
			ServerURL:  cfg.ServerURL,
		})
		if err != nil {
			return ProviderConfig{}, fmt.Errorf("dns: encode acmedns credentials: %w", err)
		}
		out.Credentials = raw
	case ProviderExec:
		raw, err := json.Marshal(execCredentials{
			Present: append([]string(nil), cfg.Present...),
			Cleanup: append([]string(nil), cfg.Cleanup...),
			Timeout: strings.TrimSpace(cfg.Timeout),
		})
		if err != nil {
			return ProviderConfig{}, fmt.Errorf("dns: encode exec credentials: %w", err)
		}
		out.Credentials = raw
	}
	return out, nil
}

// ManualInstruction tells an operator which TXT record to create.
type ManualInstruction struct {
	FQDN         string
	RecordType   string
	Value        string
	Instructions string
	ExpiresAt    time.Time
}

// DNSProvider presents and cleans up DNS-01 challenge records.
type DNSProvider interface {
	Present(ctx context.Context, fqdn, value string) error
	CleanUp(ctx context.Context, fqdn, value string) error
	CheckPropagation(ctx context.Context, fqdn, value string) error
}

// ManualDNSProvider blocks until an operator continues the order.
type ManualDNSProvider interface {
	DNSProvider
	Pending(ctx context.Context, fqdn, value string) (ManualInstruction, error)
	Continue(orderID string) error
}

// ErrProviderNotFound is returned when a provider name is not registered.
var ErrProviderNotFound = fmt.Errorf("dns: provider not configured")

// Factory resolves a provider name to a configured implementation.
type Factory struct {
	mu      sync.RWMutex
	configs map[string]ProviderConfig
}

// NewFactory constructs a provider factory.
func NewFactory() *Factory {
	return &Factory{configs: make(map[string]ProviderConfig)}
}

// Register adds or replaces a provider configuration.
func (f *Factory) Register(cfg ProviderConfig) error {
	if cfg.Name == "" {
		return fmt.Errorf("dns: provider name is required")
	}
	switch cfg.Kind {
	case ProviderManual, ProviderCloudflare, ProviderRFC2136, ProviderACMEDNS, ProviderExec:
	default:
		return fmt.Errorf("dns: unsupported provider kind %q", cfg.Kind)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.configs == nil {
		f.configs = make(map[string]ProviderConfig)
	}
	f.configs[cfg.Name] = cfg
	return nil
}

// Resolve implements the ACME issuer's DNSProviderResolver contract.
func (f *Factory) Resolve(ctx context.Context, name string) (DNSProvider, error) {
	f.mu.RLock()
	cfg, ok := f.configs[name]
	f.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrProviderNotFound, name)
	}
	return f.NewProvider(ctx, cfg)
}

// NewProvider creates a provider from configuration.
func (f *Factory) NewProvider(ctx context.Context, cfg ProviderConfig) (DNSProvider, error) {
	switch cfg.Kind {
	case ProviderManual:
		return &Manual{}, nil
	case ProviderExec:
		return newExec(cfg)
	case ProviderCloudflare:
		return newCloudflare(cfg)
	case ProviderACMEDNS:
		return newACMEDNS(cfg)
	case ProviderRFC2136:
		return newRFC2136(cfg)
	default:
		return nil, fmt.Errorf("dns: unsupported provider kind %q", cfg.Kind)
	}
}
