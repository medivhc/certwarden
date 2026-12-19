package dns

import (
	"context"
	"errors"
	"fmt"
)

// ErrManualDNS is returned by the manual provider when an automatic order
// worker tries to issue without an operator. Manual DNS remains a supported
// configuration for the interactive admin flow, but it cannot complete an
// unattended ACME order or renewal.
var ErrManualDNS = errors.New("dns: manual provider requires operator confirmation")

// Manual presents a TXT record for an operator to create by hand.
type Manual struct{}

// Present implements DNSProvider. The unattended path fails fast with a
// descriptive error instead of blocking a renewal worker forever.
func (p *Manual) Present(_ context.Context, fqdn, value string) error {
	return fmt.Errorf("%w: create TXT %s = %q, then continue the order", ErrManualDNS, fqdn, value)
}

// CleanUp implements DNSProvider.
func (p *Manual) CleanUp(context.Context, string, string) error { return nil }

// CheckPropagation implements DNSProvider.
func (p *Manual) CheckPropagation(ctx context.Context, fqdn, value string) error {
	return lookupTXT(ctx, fqdn, value)
}

// Pending returns the instruction shown to the operator.
func (p *Manual) Pending(_ context.Context, fqdn, value string) (ManualInstruction, error) {
	return ManualInstruction{
		FQDN:         fqdn,
		RecordType:   "TXT",
		Value:        value,
		Instructions: fmt.Sprintf("Create a TXT record %s with value %q, then continue the order.", fqdn, value),
	}, nil
}

// Continue releases a paused manual order.
func (p *Manual) Continue(string) error { return nil }
