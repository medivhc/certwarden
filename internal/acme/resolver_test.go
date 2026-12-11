package acme

import (
	"context"
	"errors"
	"testing"

	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/errs"
)

var _ DNSProviderResolver = (*dns.Factory)(nil)

func TestDNSFactorySatisfiesResolver(t *testing.T) {
	factory := dns.NewFactory()
	if err := factory.Register(dns.ProviderConfig{Name: "manual", Kind: dns.ProviderManual}); err != nil {
		t.Fatalf("register: %v", err)
	}
	provider, err := factory.Resolve(context.Background(), "manual")
	if !errors.Is(err, errs.ErrNotImplemented) || provider != nil {
		t.Fatalf("registered provider = (%T, %v), want (nil, ErrNotImplemented)", provider, err)
	}
	if _, err := factory.Resolve(context.Background(), "missing"); !errors.Is(err, dns.ErrProviderNotFound) {
		t.Fatalf("missing provider error = %v, want ErrProviderNotFound", err)
	}
}
