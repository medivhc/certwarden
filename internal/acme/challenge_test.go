package acme

import (
	"context"
	"errors"
	"testing"
	"time"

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

type fakeDNSMetrics struct {
	providers []string
	results   []string
	durations []time.Duration
}

func (f *fakeDNSMetrics) ObserveDNS(provider, result string, duration time.Duration) {
	f.providers = append(f.providers, provider)
	f.results = append(f.results, result)
	f.durations = append(f.durations, duration)
}

func (f *fakeDNSMetrics) ObserveACMEAttempt(ca, result string) {}
func (f *fakeDNSMetrics) ObserveACMFallback(from, to string)   {}

func TestLegoDNSProviderPresentRecordsMetrics(t *testing.T) {
	t.Setenv("LEGO_DISABLE_CNAME_SUPPORT", "true")
	metrics := &fakeDNSMetrics{}
	sentinel := errors.New("boom")

	ok := &legoDNSProvider{
		ctx:          context.Background(),
		provider:     &fakeDNSProvider{},
		providerName: "cloudflare",
		metrics:      metrics,
	}
	if err := ok.Present("example.com", "t", "k"); err != nil {
		t.Fatalf("Present: %v", err)
	}

	failing := &legoDNSProvider{
		ctx:          context.Background(),
		provider:     &fakeDNSProvider{presentErr: sentinel},
		providerName: "route53",
		metrics:      metrics,
	}
	if err := failing.Present("example.com", "t", "k"); !errors.Is(err, sentinel) {
		t.Fatalf("Present error = %v, want wrapped sentinel", err)
	}

	if len(metrics.results) != 2 {
		t.Fatalf("observed %d samples, want 2", len(metrics.results))
	}
	if metrics.providers[0] != "cloudflare" || metrics.results[0] != "success" {
		t.Fatalf("success sample = %s/%s", metrics.providers[0], metrics.results[0])
	}
	if metrics.providers[1] != "route53" || metrics.results[1] != "error" {
		t.Fatalf("error sample = %s/%s", metrics.providers[1], metrics.results[1])
	}
	for i, d := range metrics.durations {
		if d < 0 {
			t.Fatalf("sample %d duration = %v, want non-negative", i, d)
		}
	}
}

func TestNewDNS01AdapterAttachesMetricsHook(t *testing.T) {
	metrics := &fakeDNSMetrics{}
	issuer := &LegoIssuer{cfg: Config{
		Metrics:                metrics,
		DNSPropagationTimeout:  45 * time.Second,
		DNSPropagationInterval: 3 * time.Second,
	}}
	adapter := issuer.newDNS01Adapter(context.Background(), "cloudflare", &fakeDNSProvider{})
	if adapter.metrics != metrics {
		t.Fatal("adapter did not attach DNS metrics hook")
	}
	if adapter.providerName != "cloudflare" {
		t.Fatalf("providerName = %q, want cloudflare", adapter.providerName)
	}
	if adapter.timeout != 45*time.Second || adapter.interval != 3*time.Second {
		t.Fatalf("timeout/interval = %v/%v", adapter.timeout, adapter.interval)
	}

	// An ACME-only metrics implementation must not break adapter construction.
	acmeOnly := &LegoIssuer{cfg: Config{Metrics: &fakeACMEmetrics{}}}
	if got := acmeOnly.newDNS01Adapter(context.Background(), "cloudflare", &fakeDNSProvider{}); got.metrics != nil {
		t.Fatal("ACME-only metrics unexpectedly attached as DNS metrics")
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
