// Package dns provides the DNS-01 provider abstraction and the manual,
// Cloudflare, RFC2136, acme-dns, and exec implementations.
package dns

import (
	"context"
	"fmt"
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

// ProviderConfig is the resolved provider configuration.
type ProviderConfig struct {
	Name            string
	Kind            ProviderKind
	Zone            string
	CredentialsFile string
	Timeout         time.Duration
	Options         map[string]string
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
		return &RFC2136{}, nil
	default:
		return nil, fmt.Errorf("dns: unsupported provider kind %q", cfg.Kind)
	}
}
