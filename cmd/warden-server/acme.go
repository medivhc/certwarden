package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/orders"
	"github.com/medivhc/certwarden/internal/renewal"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/telemetry"
	"github.com/medivhc/certwarden/pkg/protocol"
)

const accountBootstrapTimeout = 45 * time.Second

// acmeRuntime holds the real ACME components wired into serve. It is nil when
// no certificate authority is configured, preserving the distribution-only
// server mode used by the deployment drill.
type acmeRuntime struct {
	issuer           *acme.LegoIssuer
	factory          *dns.Factory
	accounts         *acme.PersistedAccountStore
	defaultAccountID string
	accountIDs       map[string]string
	renewals         *renewal.Scheduler
	orders           *orders.Worker
}

// buildACMERuntime converts server.yaml into a lego issuer, a persistent
// account store, the DNS provider factory, and the renewal/order workers. It
// registers an account for every configured CA before returning, so a
// misconfigured CA fails serve startup instead of failing silently later.
func buildACMERuntime(
	ctx context.Context,
	cfg *config.ServerConfig,
	st store.Store,
	repo *certrepo.Service,
	master *cryptox.MasterKey,
	logger *slog.Logger,
	metrics *telemetry.Metrics,
	notifier alerts.Notifier,
) (*acmeRuntime, error) {
	if cfg == nil || len(cfg.ACME.CAs) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(cfg.ACME.Email) == "" {
		return nil, errors.New("serve: acme.email is required when acme.cas is configured")
	}
	if !cfg.ACME.AcceptTOS {
		return nil, errors.New("serve: acme.accept_tos must be true")
	}
	challenge, err := challengeType(cfg.ACME.Challenge)
	if err != nil {
		return nil, err
	}
	keyType, err := keyType(cfg.ACME.KeyType)
	if err != nil {
		return nil, err
	}
	propagationTimeout, err := config.ParseDuration(cfg.ACME.DNSPropagationTimeout, "acme.dns_propagation_timeout")
	if err != nil {
		return nil, err
	}
	propagationInterval, err := config.ParseDuration(cfg.ACME.DNSPropagationInterval, "acme.dns_propagation_interval")
	if err != nil {
		return nil, err
	}

	factory := dns.NewFactory()
	for name, provider := range cfg.DNS.Providers {
		timeout := time.Duration(0)
		if provider.Timeout != "" {
			timeout, err = config.ParseDuration(provider.Timeout, "dns.providers["+name+"].timeout")
			if err != nil {
				return nil, err
			}
		}
		if err := factory.Register(dns.ProviderConfig{
			Name:            name,
			Kind:            dns.ProviderKind(provider.Type),
			Zone:            provider.Zone,
			CredentialsFile: provider.CredentialsFile,
			Timeout:         timeout,
		}); err != nil {
			return nil, fmt.Errorf("serve: dns provider %s: %w", name, err)
		}
	}
	if err := registerStoredDNSProviders(ctx, st, master, factory); err != nil {
		return nil, err
	}
	defaultProvider := cfg.DNS.DefaultProvider
	if defaultProvider == "" && len(cfg.DNS.Providers) == 1 {
		for name := range cfg.DNS.Providers {
			defaultProvider = name
		}
	}
	if challenge == protocol.ChallengeDNS01 && defaultProvider == "" {
		return nil, errors.New("serve: dns.default_provider is required for dns-01")
	}
	if challenge == protocol.ChallengeDNS01 {
		switch dns.ProviderKind(cfg.DNS.Providers[defaultProvider].Type) {
		case dns.ProviderManual:
			logger.Warn("dns-01 uses the manual provider; unattended orders and renewals will fail until an API provider is configured",
				"provider", defaultProvider)
		}
	}

	cas := make([]acme.CAConfig, 0, len(cfg.ACME.CAs))
	for _, ca := range cfg.ACME.CAs {
		var eabHMAC []byte
		if ca.EABHMACFile != "" {
			eabHMAC, err = os.ReadFile(ca.EABHMACFile)
			if err != nil {
				return nil, fmt.Errorf("serve: read eab hmac for %s: %w", ca.Name, err)
			}
		}
		cas = append(cas, acme.CAConfig{
			Name:           ca.Name,
			DirectoryURL:   ca.DirectoryURL,
			Email:          cfg.ACME.Email,
			EABKID:         ca.EABKID,
			EABHMAC:        eabHMAC,
			PreferredChain: ca.PreferredChain,
			Profile:        ca.Profile,
		})
	}

	accounts, err := acme.NewPersistedAccountStore(st, master, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	var trustPool *x509.CertPool
	var httpClient *http.Client
	if cfg.ACME.CAFile != "" {
		// Start from the system roots so a private CA added below does not
		// break public ACME CAs in a dual-channel (public + internal) setup.
		if sys, sysErr := x509.SystemCertPool(); sysErr == nil && sys != nil {
			trustPool = sys
		} else {
			trustPool = x509.NewCertPool()
		}
		pemData, readErr := os.ReadFile(cfg.ACME.CAFile)
		if readErr != nil {
			return nil, fmt.Errorf("serve: read acme.ca_file: %w", readErr)
		}
		if !trustPool.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("serve: acme.ca_file %s has no certificates", cfg.ACME.CAFile)
		}
		httpClient = &http.Client{
			Timeout: 90 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{RootCAs: trustPool, MinVersion: tls.VersionTLS12},
			},
		}
	}
	retryPolicy, err := acmeRetryPolicy(cfg.ACME.Retry)
	if err != nil {
		return nil, err
	}
	breakerCooldown, err := config.ParseDuration(cfg.ACME.Failover.Cooldown, "acme.failover.cooldown")
	if err != nil {
		return nil, err
	}
	defaultCA := cfg.ACME.DefaultCA
	if defaultCA == "" {
		defaultCA = cas[0].Name
	}
	issuer, err := acme.NewLegoIssuerWithConfig(acme.Config{
		CAs:                     cas,
		DefaultCA:               defaultCA,
		FallbackCAs:             append([]string(nil), cfg.ACME.Failover.FallbackCAs...),
		Retry:                   retryPolicy,
		Breaker:                 acme.BreakerConfig{FailureThreshold: cfg.ACME.Failover.FailureThreshold, Cooldown: breakerCooldown},
		Metrics:                 metrics,
		Accounts:                accounts,
		DNSProviders:            factory,
		HTTPClient:              httpClient,
		IssuedRootCAs:           trustPool,
		DNSPropagationTimeout:   propagationTimeout,
		DNSPropagationInterval:  propagationInterval,
		HTTP01Interface:         cfg.ACME.HTTP01Interface,
		HTTP01Port:              cfg.ACME.HTTP01Port,
		SkipDNSPropagationCheck: cfg.ACME.SkipDNSPropagationCheck,
		CertificatePEM:          certificatePEMLoader(repo),
	})
	if err != nil {
		return nil, err
	}

	accountIDs := make(map[string]string, len(cas))
	for _, ca := range cas {
		accountCtx, cancel := context.WithTimeout(ctx, accountBootstrapTimeout)
		account, ensureErr := issuer.EnsureAccount(accountCtx, acme.AccountRequest{CAName: ca.Name})
		cancel()
		if ensureErr != nil {
			return nil, fmt.Errorf("serve: ensure ACME account for %s: %w", ca.Name, ensureErr)
		}
		accountIDs[ca.Name] = account.ID
		logger.Info("ACME account ready", "ca", ca.Name, "account_id", account.ID)
	}
	issuer.SetAccountIDs(accountIDs)
	defaultAccount := accountIDs[defaultCA]

	before, err := config.ParseDuration(cfg.Renewal.Before, "renewal.before")
	if err != nil {
		return nil, err
	}
	checkInterval, err := config.ParseDuration(cfg.Renewal.CheckInterval, "renewal.check_interval")
	if err != nil {
		return nil, err
	}
	backoff := make([]time.Duration, 0, len(cfg.Renewal.RetryBackoff))
	for _, raw := range cfg.Renewal.RetryBackoff {
		parsed, err := config.ParseDuration(raw, "renewal.retry_backoff")
		if err != nil {
			return nil, err
		}
		backoff = append(backoff, parsed)
	}

	alertRules, err := cfg.Alerts.AlertRules()
	if err != nil {
		return nil, err
	}
	alertMinInterval, err := cfg.Alerts.MinIntervalDuration()
	if err != nil {
		return nil, err
	}
	scheduler := renewal.NewSchedulerWithOptions(st, issuer, renewal.Options{
		Before:           before,
		CheckInterval:    checkInterval,
		RetryBackoff:     backoff,
		KeyType:          keyType,
		Challenge:        challenge,
		DNSProvider:      defaultProvider,
		AccountID:        defaultAccount,
		Saver:            repo,
		GC:               repo,
		Metrics:          metrics,
		Alerts:           notifier,
		AlertRules:       alertRules,
		AlertMinInterval: alertMinInterval,
		Concurrency:      cfg.Renewal.Concurrency,
		Logger:           logger,
	})
	worker := orders.NewWorkerWithOptions(st, issuer, factory, orders.Options{
		AccountID:     defaultAccount,
		KeyType:       keyType,
		Challenge:     challenge,
		DNSProvider:   defaultProvider,
		CheckInterval: checkInterval,
		RetryBackoff:  backoff,
		Saver:         repo,
		Metrics:       metrics,
		Logger:        logger,
	})
	return &acmeRuntime{
		issuer:           issuer,
		factory:          factory,
		accounts:         accounts,
		defaultAccountID: defaultAccount,
		accountIDs:       accountIDs,
		renewals:         scheduler,
		orders:           worker,
	}, nil
}

// registerStoredDNSProviders loads DB-managed providers added through the
// admin API, decrypts their config in memory, and registers them in the live
// factory so orders can resolve them without restarting serve.
func registerStoredDNSProviders(ctx context.Context, st store.Store, master *cryptox.MasterKey, factory *dns.Factory) error {
	providers, err := st.ListDNSProviders(ctx)
	if err != nil {
		return fmt.Errorf("serve: list stored dns providers: %w", err)
	}
	for _, provider := range providers {
		plain, err := master.DecryptConfig(provider.Name, provider.Kind, provider.ConfigEnc)
		if err != nil {
			return fmt.Errorf("serve: decrypt dns provider %s: %w", provider.Name, err)
		}
		var cfg dns.ManagedConfig
		if err := json.Unmarshal(plain, &cfg); err != nil {
			return fmt.Errorf("serve: decode dns provider %s: %w", provider.Name, err)
		}
		if cfg.Name != provider.Name || cfg.Kind != provider.Kind {
			return fmt.Errorf("serve: dns provider %s config identity does not match its row", provider.Name)
		}
		providerCfg, err := dns.ManagedProviderConfig(cfg)
		if err != nil {
			return fmt.Errorf("serve: dns provider %s: %w", provider.Name, err)
		}
		if err := factory.Register(providerCfg); err != nil {
			return fmt.Errorf("serve: dns provider %s: %w", provider.Name, err)
		}
	}
	return nil
}

func acmeRetryPolicy(c config.ACMERetryConfig) (acme.RetryPolicy, error) {
	parse := func(raw, field string, fallback time.Duration) (time.Duration, error) {
		if strings.TrimSpace(raw) == "" {
			return fallback, nil
		}
		return config.ParseDuration(raw, field)
	}
	initial, err := parse(c.InitialBackoff, "acme.retry.initial_backoff", 2*time.Second)
	if err != nil {
		return acme.RetryPolicy{}, err
	}
	maxBackoff, err := parse(c.MaxBackoff, "acme.retry.max_backoff", 30*time.Second)
	if err != nil {
		return acme.RetryPolicy{}, err
	}
	return acme.RetryPolicy{
		MaxAttempts:    c.MaxAttempts,
		InitialBackoff: initial,
		MaxBackoff:     maxBackoff,
		Multiplier:     c.Multiplier,
		Jitter:         c.Jitter,
	}, nil
}

func certificatePEMLoader(repo *certrepo.Service) func(context.Context, string) ([]byte, error) {
	return func(ctx context.Context, certID string) ([]byte, error) {
		version, err := repo.CurrentVersion(ctx, certID)
		if err != nil {
			return nil, err
		}
		if version == nil || version.CertPEMPath == "" {
			return nil, fmt.Errorf("serve: certificate %s has no leaf PEM", certID)
		}
		// #nosec G703 -- path is operator-configured or read from the server database
		return os.ReadFile(version.CertPEMPath)
	}
}

func challengeType(raw string) (protocol.ChallengeType, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "dns-01":
		return protocol.ChallengeDNS01, nil
	case "http-01":
		return protocol.ChallengeHTTP01, nil
	default:
		return "", fmt.Errorf("serve: unsupported acme.challenge %q", raw)
	}
}

func keyType(raw string) (protocol.KeyType, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "ecdsa-p256":
		return protocol.KeyTypeECDSAP256, nil
	case "rsa-2048":
		return protocol.KeyTypeRSA2048, nil
	case "rsa-4096":
		return protocol.KeyTypeRSA4096, nil
	default:
		return "", fmt.Errorf("serve: unsupported acme.key_type %q", raw)
	}
}
