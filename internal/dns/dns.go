// Package dns provides the DNS-01 provider abstraction and the manual,
// Cloudflare, RFC2136, acme-dns, and exec implementations.
package dns

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/errs"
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

// Factory resolves a provider name to a configured implementation.
type Factory struct{}

// NewFactory constructs a provider factory.
func NewFactory() *Factory {
	return &Factory{}
}

// NewProvider creates a provider from configuration.
func (f *Factory) NewProvider(ctx context.Context, cfg ProviderConfig) (DNSProvider, error) {
	return nil, errs.ErrNotImplemented
}
