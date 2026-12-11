package acme

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/model"
)

// Errors returned by the lego-backed issuer.
var (
	ErrNotConfigured        = errors.New("acme: issuer is not configured")
	ErrNoCA                 = errors.New("acme: certificate authority not configured")
	ErrNoAccount            = errors.New("acme: account not found")
	ErrNoDNSProvider        = errors.New("acme: no DNS-01 provider resolver configured")
	ErrUnsupportedChallenge = errors.New("acme: unsupported challenge type")
	ErrCertificateLoader    = errors.New("acme: certificate PEM loader is not configured")
)

// CAConfig describes one ACME certificate authority. Multiple entries allow a
// single server to issue through Let's Encrypt, ZeroSSL, or a private CA.
type CAConfig struct {
	Name         string
	DirectoryURL string
	Email        string
	EABKID       string
	// EABHMAC is either the raw HMAC key or its base64/base64url encoding, as
	// shipped by CAs such as ZeroSSL.
	EABHMAC        []byte
	PreferredChain string
	Profile        string
}

// DNSProvider is the provider contract from internal/dns. It is aliased here
// for readability in the issuer configuration.
type DNSProvider = dns.DNSProvider

// DNSProviderResolver resolves a configured provider name to an implementation.
// req.DNSProvider is passed through from IssueRequest.
type DNSProviderResolver interface {
	Resolve(ctx context.Context, name string) (dns.DNSProvider, error)
}

// DNSProviderResolverFunc adapts a function to DNSProviderResolver.
type DNSProviderResolverFunc func(ctx context.Context, name string) (dns.DNSProvider, error)

// Resolve implements DNSProviderResolver.
func (f DNSProviderResolverFunc) Resolve(ctx context.Context, name string) (dns.DNSProvider, error) {
	return f(ctx, name)
}

// Config controls the lego issuer. CAs must be non-empty for real issuance.
type Config struct {
	CAs                    []CAConfig
	DefaultCA              string
	DefaultAccountID       string
	Accounts               AccountStore
	DNSProviders           DNSProviderResolver
	HTTPClient             *http.Client
	UserAgent              string
	DNSPropagationTimeout  time.Duration
	DNSPropagationInterval time.Duration
	CertificateTimeout     time.Duration
	HTTP01Interface        string
	HTTP01Port             string
	// SkipDNSPropagationCheck disables lego's recursive/authoritative NS
	// pre-check before the challenge is reported to the CA. Use this only when
	// propagation is verified out of band (for example, a fake CA in tests).
	SkipDNSPropagationCheck bool
	// IssuedRootCAs verifies the issued certificate chain. Nil means the system
	// trust store.
	IssuedRootCAs *x509.CertPool
	// CertificatePEM loads the current leaf certificate for revocation.
	CertificatePEM func(ctx context.Context, certID string) ([]byte, error)
	// AccountForCertificate optionally selects the account used to revoke a
	// certificate. This is required when multiple CAs are configured; when nil,
	// the default account is used.
	AccountForCertificate func(ctx context.Context, cert *model.Certificate) (accountID string, err error)
	// Now is injectable for expiry validation tests.
	Now func() time.Time
}

func (c Config) withDefaults() Config {
	if c.Accounts == nil {
		c.Accounts = NewMemoryAccountStore()
	}
	if c.DNSPropagationTimeout <= 0 {
		c.DNSPropagationTimeout = 120 * time.Second
	}
	if c.DNSPropagationInterval <= 0 {
		c.DNSPropagationInterval = dns01.DefaultPollingInterval
	}
	if c.CertificateTimeout <= 0 {
		c.CertificateTimeout = 2 * time.Minute
	}
	if c.HTTP01Port == "" {
		c.HTTP01Port = "80"
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.DefaultCA == "" && len(c.CAs) == 1 {
		c.DefaultCA = c.CAs[0].Name
	}
	return c
}

// Validate checks the multi-CA configuration without contacting any CA.
func (c Config) Validate() error {
	if len(c.CAs) == 0 {
		return ErrNotConfigured
	}
	names := make(map[string]struct{}, len(c.CAs))
	for i, ca := range c.CAs {
		if strings.TrimSpace(ca.Name) == "" {
			return fmt.Errorf("acme: ca[%d]: name is required", i)
		}
		if _, exists := names[ca.Name]; exists {
			return fmt.Errorf("acme: duplicate ca name %q", ca.Name)
		}
		names[ca.Name] = struct{}{}
		u, err := url.Parse(ca.DirectoryURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("acme: ca %q: invalid directory_url %q", ca.Name, ca.DirectoryURL)
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			return fmt.Errorf("acme: ca %q: directory_url must use http(s)", ca.Name)
		}
		if (ca.EABKID == "") != (len(ca.EABHMAC) == 0) {
			return fmt.Errorf("acme: ca %q: EAB kid and hmac must be set together", ca.Name)
		}
	}
	if c.DefaultCA != "" {
		if _, ok := names[c.DefaultCA]; !ok {
			return fmt.Errorf("acme: default ca %q is not configured", c.DefaultCA)
		}
	}
	return nil
}

func (c Config) resolveCA(name, directoryURL string) (CAConfig, error) {
	if name == "" && directoryURL == "" {
		name = c.DefaultCA
		if name == "" {
			return CAConfig{}, ErrNoCA
		}
	}
	for _, ca := range c.CAs {
		if name != "" && ca.Name != name {
			continue
		}
		if directoryURL != "" && ca.DirectoryURL != directoryURL {
			continue
		}
		return ca, nil
	}
	if name != "" {
		return CAConfig{}, fmt.Errorf("%w: %q", ErrNoCA, name)
	}
	return CAConfig{}, fmt.Errorf("%w: %q", ErrNoCA, directoryURL)
}

func (c Config) caForAccount(account *StoredAccount) (CAConfig, error) {
	if account == nil {
		return CAConfig{}, ErrNoAccount
	}
	ca, err := c.resolveCA(account.CAName, account.DirectoryURL)
	if err == nil {
		if ca.Email == "" {
			ca.Email = account.Email
		}
		return ca, nil
	}
	// A persisted account may outlive the current CA list. It is still safe to
	// use when it carries a directory URL and that URL is configured.
	for _, candidate := range c.CAs {
		if candidate.DirectoryURL == account.DirectoryURL {
			if candidate.Email == "" {
				candidate.Email = account.Email
			}
			return candidate, nil
		}
	}
	return CAConfig{}, err
}
