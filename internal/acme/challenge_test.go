package acme

import (
	"context"
	"errors"
	"testing"

	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type fakeDNSProvider struct {
	presentFQDN  string
	presentValue string
	presentErr   error
	cleanupFQDN  string
	cleanupValue string
	cleanupCtx   context.Context
	cleanupErr   error
}

func (p *fakeDNSProvider) Present(_ context.Context, fqdn, value string) error {
	p.presentFQDN, p.presentValue = fqdn, value
	return p.presentErr
}

func (p *fakeDNSProvider) CleanUp(ctx context.Context, fqdn, value string) error {
	p.cleanupCtx, p.cleanupFQDN, p.cleanupValue = ctx, fqdn, value
	return p.cleanupErr
}

func (p *fakeDNSProvider) CheckPropagation(context.Context, string, string) error { return nil }

func TestLegoDNSProviderPresentAndCleanUp(t *testing.T) {
	t.Setenv("LEGO_DISABLE_CNAME_SUPPORT", "true")
	fake := &fakeDNSProvider{}
	ctx := context.Background()
	provider := &legoDNSProvider{ctx: ctx, provider: fake}

	const domain = "example.com"
	const token = "token"
	const keyAuth = "key-auth"
	info := dns01.GetChallengeInfo(domain, keyAuth)
	fqdn, value := info.FQDN, info.Value

	if err := provider.Present(domain, token, keyAuth); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if fake.presentFQDN != fqdn || fake.presentValue != value {
		t.Fatalf("Present got (%q,%q), want (%q,%q)", fake.presentFQDN, fake.presentValue, fqdn, value)
	}
	if err := provider.CleanUp(domain, token, keyAuth); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	if fake.cleanupFQDN != fqdn || fake.cleanupValue != value {
		t.Fatalf("CleanUp got (%q,%q), want (%q,%q)", fake.cleanupFQDN, fake.cleanupValue, fqdn, value)
	}
	if fake.cleanupCtx == nil {
		t.Fatal("cleanup context was nil")
	}
}

func TestLegoDNSProviderPresentError(t *testing.T) {
	t.Setenv("LEGO_DISABLE_CNAME_SUPPORT", "true")
	sentinel := errors.New("boom")
	provider := &legoDNSProvider{ctx: context.Background(), provider: &fakeDNSProvider{presentErr: sentinel}}
	if err := provider.Present("example.com", "t", "k"); !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want wrapped sentinel", err)
	}
}

func TestRequestedChallengeDefaultsToDNS01(t *testing.T) {
	challenge, err := requestedChallenge("")
	if err != nil {
		t.Fatalf("default challenge: %v", err)
	}
	if challenge != protocol.ChallengeDNS01 {
		t.Fatalf("default challenge = %q, want dns-01", challenge)
	}
	if _, err := requestedChallenge(protocol.ChallengeHTTP01); err != nil {
		t.Fatalf("http-01 should be supported: %v", err)
	}
	if _, err := requestedChallenge(protocol.ChallengeTLSALPN01); err == nil {
		t.Fatal("expected tls-alpn-01 to be rejected")
	}
}

func TestWildcardRequiresDNS01(t *testing.T) {
	if err := validateChallengeForNames(protocol.ChallengeDNS01, []string{"*.example.com"}); err != nil {
		t.Fatalf("dns-01 wildcard: %v", err)
	}
	if err := validateChallengeForNames(protocol.ChallengeHTTP01, []string{"*.example.com"}); err == nil {
		t.Fatal("expected wildcard HTTP-01 rejection")
	}
}
