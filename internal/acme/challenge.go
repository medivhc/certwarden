package acme

import (
	"context"
	"fmt"
	"time"

	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// dnsPresentMetrics is the subset of the telemetry hook used by the DNS-01
// adapter. *telemetry.Metrics implements it; tests can supply a fake.
type dnsPresentMetrics interface {
	ObserveDNS(provider, result string, duration time.Duration)
}

// legoDNSProvider adapts certwarden's DNSProvider to lego's synchronous
// challenge.Provider. lego performs the authoritative-NS propagation check;
// certwarden's CheckPropagation remains available for the manual order flow.
type legoDNSProvider struct {
	ctx          context.Context
	provider     dns.DNSProvider
	providerName string
	metrics      dnsPresentMetrics
	timeout      time.Duration
	interval     time.Duration
}

func (p *legoDNSProvider) Present(domain, token, keyAuth string) error {
	start := time.Now()
	info := dns01.GetChallengeInfo(domain, keyAuth)
	err := p.provider.Present(p.ctx, info.FQDN, info.Value)
	if p.metrics != nil {
		result := "success"
		if err != nil {
			result = "error"
		}
		p.metrics.ObserveDNS(p.providerName, result, time.Since(start))
	}
	if err != nil {
		return fmt.Errorf("dns present %s: %w", info.FQDN, err)
	}
	return nil
}

func (p *legoDNSProvider) CleanUp(domain, token, keyAuth string) error {
	info := dns01.GetChallengeInfo(domain, keyAuth)
	fqdn, value := info.FQDN, info.Value
	// Cleanup must still run if issuance was canceled.
	ctx := context.WithoutCancel(p.ctx)
	if err := p.provider.CleanUp(ctx, fqdn, value); err != nil {
		return fmt.Errorf("dns cleanup %s: %w", fqdn, err)
	}
	return nil
}

// Timeout implements lego's challenge.ProviderTimeout.
func (p *legoDNSProvider) Timeout() (timeout, interval time.Duration) {
	return p.timeout, p.interval
}

func requestedChallenge(t protocol.ChallengeType) (protocol.ChallengeType, error) {
	if t == "" {
		return protocol.ChallengeDNS01, nil
	}
	switch t {
	case protocol.ChallengeDNS01, protocol.ChallengeHTTP01:
		return t, nil
	default:
		return "", fmt.Errorf("%w: %s", ErrUnsupportedChallenge, t)
	}
}

func validateChallengeForNames(challengeType protocol.ChallengeType, names []string) error {
	if challengeType == protocol.ChallengeDNS01 {
		return nil
	}
	for _, name := range names {
		if len(name) > 2 && name[:2] == "*." {
			return fmt.Errorf("%w: wildcard %q requires dns-01", ErrUnsupportedChallenge, name)
		}
	}
	return nil
}
