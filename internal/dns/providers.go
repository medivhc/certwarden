package dns

import (
	"context"

	"github.com/medivhc/certwarden/internal/errs"
)

// Manual presents a TXT record and waits for an operator to continue.
type Manual struct{}

// Present implements DNSProvider.
func (p *Manual) Present(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CleanUp implements DNSProvider.
func (p *Manual) CleanUp(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CheckPropagation implements DNSProvider.
func (p *Manual) CheckPropagation(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// Pending returns the instruction shown to the operator.
func (p *Manual) Pending(ctx context.Context, fqdn, value string) (ManualInstruction, error) {
	return ManualInstruction{}, errs.ErrNotImplemented
}

// Continue releases a paused manual order.
func (p *Manual) Continue(orderID string) error {
	return errs.ErrNotImplemented
}

// Cloudflare manages records through the Cloudflare API.
type Cloudflare struct{}

// Present implements DNSProvider.
func (p *Cloudflare) Present(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CleanUp implements DNSProvider.
func (p *Cloudflare) CleanUp(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CheckPropagation implements DNSProvider.
func (p *Cloudflare) CheckPropagation(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// RFC2136 manages records using dynamic DNS updates.
type RFC2136 struct{}

// Present implements DNSProvider.
func (p *RFC2136) Present(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CleanUp implements DNSProvider.
func (p *RFC2136) CleanUp(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CheckPropagation implements DNSProvider.
func (p *RFC2136) CheckPropagation(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// ACMEDNS manages records through an acme-dns instance.
type ACMEDNS struct{}

// Present implements DNSProvider.
func (p *ACMEDNS) Present(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CleanUp implements DNSProvider.
func (p *ACMEDNS) CleanUp(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CheckPropagation implements DNSProvider.
func (p *ACMEDNS) CheckPropagation(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// Exec delegates record management to a locally configured command.
type Exec struct{}

// Present implements DNSProvider.
func (p *Exec) Present(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CleanUp implements DNSProvider.
func (p *Exec) CleanUp(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}

// CheckPropagation implements DNSProvider.
func (p *Exec) CheckPropagation(ctx context.Context, fqdn, value string) error {
	return errs.ErrNotImplemented
}
