package acme

import (
	"context"
	"crypto"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/certcrypto"
	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/go-acme/lego/v4/challenge/http01"
	"github.com/go-acme/lego/v4/lego"
	"github.com/go-acme/lego/v4/registration"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// legoUser adapts a stored account to lego's registration.User interface.
type legoUser struct {
	email string
	reg   *registration.Resource
	key   crypto.PrivateKey
}

// GetEmail implements registration.User.
func (u *legoUser) GetEmail() string { return u.email }

// GetRegistration implements registration.User.
func (u *legoUser) GetRegistration() *registration.Resource { return u.reg }

// GetPrivateKey implements registration.User.
func (u *legoUser) GetPrivateKey() crypto.PrivateKey { return u.key }

// LegoIssuer implements Issuer and AccountManager using go-acme/lego/v4.
type LegoIssuer struct {
	cfg      Config
	accounts AccountStore

	mu         sync.RWMutex
	accountIDs map[string]string
	runner     *failoverRunner
}

var (
	_ Issuer         = (*LegoIssuer)(nil)
	_ AccountManager = (*LegoIssuer)(nil)
)

// NewLegoIssuer constructs a lego-backed issuer without CA configuration. It is
// kept for compatibility with the W-02 skeleton; callers must use
// NewLegoIssuerWithConfig for real issuance.
func NewLegoIssuer() *LegoIssuer {
	cfg := Config{}.withDefaults()
	return &LegoIssuer{cfg: cfg, accounts: cfg.Accounts, accountIDs: map[string]string{}}
}

// NewLegoIssuerWithConfig constructs a multi-CA lego issuer.
func NewLegoIssuerWithConfig(cfg Config) (*LegoIssuer, error) {
	cfg = cfg.withDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	ids := make(map[string]string, len(cfg.AccountIDsByCA))
	for name, id := range cfg.AccountIDsByCA {
		ids[name] = id
	}
	return &LegoIssuer{cfg: cfg, accounts: cfg.Accounts, accountIDs: ids}, nil
}

// EnsureAccount implements AccountManager. It reuses an account for
// (ca_name, email) or registers a new one, optionally with EAB.
func (l *LegoIssuer) EnsureAccount(ctx context.Context, req AccountRequest) (_ *Account, err error) {
	ctx, _ = tracing.Start(ctx, "acme.account.ensure")
	tracing.Emit(ctx, tracing.LevelInfo, "acme.account.ensure.start",
		tracing.Str("ca", req.CAName),
		tracing.Str("email", req.Email),
	)
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "acme.account.ensure.error", err, tracing.Str("ca", req.CAName))
		}
		tracing.End(ctx)
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(l.cfg.CAs) == 0 {
		return nil, ErrNotConfigured
	}
	ca, err := l.cfg.resolveCA(req.CAName, req.DirectoryURL)
	if err != nil {
		return nil, err
	}
	email := req.Email
	if email == "" {
		email = ca.Email
	}
	if email == "" {
		return nil, fmt.Errorf("acme: ca %q: account email is required", ca.Name)
	}
	eabKID, eabHMAC := ca.EABKID, ca.EABHMAC
	if req.EABKID != "" || len(req.EABHMAC) > 0 {
		eabKID, eabHMAC = req.EABKID, req.EABHMAC
	}
	if (eabKID == "") != (len(eabHMAC) == 0) {
		return nil, fmt.Errorf("acme: ca %q: EAB kid and hmac must be set together", ca.Name)
	}

	existing, err := l.accounts.FindByCAEmail(ctx, ca.Name, email)
	if err != nil && !errors.Is(err, ErrAccountNotFound) {
		return nil, fmt.Errorf("acme: load account: %w", err)
	}
	if existing != nil && existing.KID != "" {
		account := accountFromStored(existing)
		tracing.Emit(ctx, tracing.LevelInfo, "acme.account.ensure.done",
			tracing.Str("ca", ca.Name),
			tracing.Str("account_id", account.ID),
			tracing.Bool("reused", true),
		)
		return account, nil
	}

	accountKey, err := certcrypto.GeneratePrivateKey(certcrypto.EC256)
	if err != nil {
		return nil, fmt.Errorf("acme: generate account key: %w", err)
	}
	user := &legoUser{email: email, key: accountKey}
	client, err := l.newLegoClient(ca, user, certcrypto.EC256)
	if err != nil {
		return nil, err
	}

	var reg *registration.Resource
	if eabKID != "" {
		reg, err = client.Registration.RegisterWithExternalAccountBinding(registration.RegisterEABOptions{
			TermsOfServiceAgreed: true,
			Kid:                  eabKID,
			HmacEncoded:          encodeEABHMAC(eabHMAC),
		})
	} else {
		reg, err = client.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true})
	}
	if err != nil {
		// A concurrent registration or a pre-existing key may have created the
		// account already. Resolve by key before giving up.
		if resolved, resolveErr := client.Registration.ResolveAccountByKey(); resolveErr == nil {
			reg = resolved
		} else {
			return nil, fmt.Errorf("acme: register account for %q: %w", email, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reg == nil || reg.URI == "" {
		return nil, fmt.Errorf("acme: registration for %q returned no account URL", email)
	}

	id := ""
	createdAt := l.cfg.Now().UTC()
	if existing != nil {
		id = existing.ID
		createdAt = existing.CreatedAt
	} else {
		id, err = newAccountID()
		if err != nil {
			return nil, fmt.Errorf("acme: generate account id: %w", err)
		}
	}
	now := l.cfg.Now().UTC()
	stored := &StoredAccount{
		ID:            id,
		CAName:        ca.Name,
		DirectoryURL:  ca.DirectoryURL,
		Email:         email,
		KID:           reg.URI,
		PrivateKeyPEM: certcrypto.PEMEncode(accountKey),
		CreatedAt:     createdAt,
		UpdatedAt:     now,
	}
	if err := l.accounts.Save(ctx, stored); err != nil {
		return nil, fmt.Errorf("acme: save account: %w", err)
	}
	account := accountFromStored(stored)
	tracing.Emit(ctx, tracing.LevelInfo, "acme.account.ensure.done",
		tracing.Str("ca", ca.Name),
		tracing.Str("account_id", account.ID),
		tracing.Bool("reused", false),
	)
	return account, nil
}

// Issue implements Issuer using DNS-01 by default.
func (l *LegoIssuer) Issue(ctx context.Context, req IssueRequest) (_ *IssueResult, err error) {
	ctx, _ = tracing.Start(ctx, "acme.issue")
	issueStart := time.Now()
	tracing.Emit(ctx, tracing.LevelInfo, "acme.issue.start",
		tracing.Int("domains", int64(len(req.Names))),
		tracing.Str("challenge", string(req.Challenge)),
		tracing.Str("key_type", string(req.KeyType)),
		tracing.Str("account_id", req.AccountID),
	)
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "acme.issue.error", err, tracing.Int("domains", int64(len(req.Names))))
		}
		tracing.End(ctx)
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(l.cfg.CAs) == 0 {
		return nil, ErrNotConfigured
	}
	names, err := normalizeNames(req.Names)
	if err != nil {
		return nil, err
	}
	challengeType, err := requestedChallenge(req.Challenge)
	if err != nil {
		return nil, err
	}
	if err := validateChallengeForNames(challengeType, names); err != nil {
		return nil, err
	}
	account, err := l.resolveIssueAccount(ctx, req.AccountID)
	if err != nil {
		return nil, err
	}
	primaryCA, err := l.cfg.caForAccount(account)
	if err != nil {
		return nil, err
	}
	keyType, err := legoKeyType(req.KeyType)
	if err != nil {
		return nil, err
	}
	candidates, err := l.candidates(primaryCA)
	if err != nil {
		return nil, err
	}
	result, usedCA, err := l.failover().run(ctx, candidates, func(ctx context.Context, ca CAConfig) (*IssueResult, error) {
		attemptAccount, err := l.accountForCA(ctx, ca, primaryCA.Name, account)
		if err != nil {
			return nil, err
		}
		return l.issueWithAccount(ctx, ca, attemptAccount, req, names, challengeType, keyType)
	})
	if err != nil {
		return nil, err
	}
	tracing.Emit(ctx, tracing.LevelInfo, "acme.issue.done",
		tracing.Str("ca", usedCA.Name),
		tracing.Str("serial", result.Serial),
		tracing.Str("fingerprint_sha256", result.Fingerprint),
		tracing.Int("domains", int64(len(names))),
		tracing.Dur("dur", time.Since(issueStart)),
	)
	return result, nil
}

// issueWithAccount performs one obtain attempt against a specific CA/account.
func (l *LegoIssuer) issueWithAccount(ctx context.Context, ca CAConfig, account *StoredAccount, req IssueRequest, names []string, challengeType protocol.ChallengeType, keyType certcrypto.KeyType) (*IssueResult, error) {
	user, err := userFromStored(account)
	if err != nil {
		return nil, err
	}
	client, err := l.newLegoClient(ca, user, keyType)
	if err != nil {
		return nil, err
	}
	if err := l.configureChallenge(ctx, client, challengeType, req.DNSProvider); err != nil {
		return nil, err
	}
	privateKey, err := certcrypto.GeneratePrivateKey(keyType)
	if err != nil {
		return nil, fmt.Errorf("acme: generate certificate key: %w", err)
	}
	obtainStart := time.Now()
	tracing.Emit(ctx, tracing.LevelInfo, "acme.obtain.start",
		tracing.Str("ca", ca.Name),
		tracing.Int("domains", int64(len(names))),
	)
	resource, err := client.Certificate.Obtain(certificate.ObtainRequest{
		Domains:        names,
		PrivateKey:     privateKey,
		Bundle:         false,
		PreferredChain: ca.PreferredChain,
		Profile:        ca.Profile,
	})
	if err != nil {
		tracing.EmitError(ctx, "acme.obtain.error", err,
			tracing.Str("ca", ca.Name),
			tracing.Dur("dur", time.Since(obtainStart)),
		)
		return nil, fmt.Errorf("acme: obtain certificate for %v: %w", names, err)
	}
	tracing.Emit(ctx, tracing.LevelInfo, "acme.obtain.done",
		tracing.Str("ca", ca.Name),
		tracing.Dur("dur", time.Since(obtainStart)),
	)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	privateKeyPEM := resource.PrivateKey
	if len(privateKeyPEM) == 0 {
		privateKeyPEM = certcrypto.PEMEncode(privateKey)
	}
	validated, err := validateIssued(resource.Certificate, resource.IssuerCertificate, privateKeyPEM, names, l.cfg.IssuedRootCAs, l.cfg.Now())
	if err != nil {
		return nil, err
	}
	leaf := validated.leaf
	return &IssueResult{
		CertPEM:       append([]byte(nil), resource.Certificate...),
		ChainPEM:      append([]byte(nil), validated.chainPEM...),
		FullchainPEM:  validated.fullchain,
		PrivateKeyPEM: append([]byte(nil), privateKeyPEM...),
		Serial:        leaf.SerialNumber.String(),
		Fingerprint:   certificateFingerprint(leaf),
		NotBefore:     leaf.NotBefore.UTC(),
		NotAfter:      leaf.NotAfter.UTC(),
		// lego's Certifier does not expose the ACME order URL. The certificate
		// URL is available on the resource but must not be mistaken for it.
		ACMEOrderURL: "",
		CAName:       ca.Name,
		AccountID:    account.ID,
	}, nil
}

// candidates returns the primary CA followed by configured fallbacks, without
// duplicates. The primary account's CA always wins.
func (l *LegoIssuer) candidates(primary CAConfig) ([]CAConfig, error) {
	out := []CAConfig{primary}
	seen := map[string]struct{}{primary.Name: {}}
	for _, name := range l.cfg.FallbackCAs {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		ca, err := l.cfg.resolveCA(name, "")
		if err != nil {
			return nil, err
		}
		seen[name] = struct{}{}
		out = append(out, ca)
	}
	return out, nil
}

// accountForCA returns the account used for a candidate CA. The primary
// account is reused for the primary CA; fallbacks resolve through
// AccountIDsByCA or the persisted (CA name, email) index.
func (l *LegoIssuer) accountForCA(ctx context.Context, ca CAConfig, primaryName string, primary *StoredAccount) (*StoredAccount, error) {
	if ca.Name == primaryName {
		return primary, nil
	}
	if id := l.accountIDForCA(ca.Name); id != "" {
		account, err := l.accounts.Get(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrNoAccount, id, err)
		}
		return account, nil
	}
	if ca.Email != "" {
		account, err := l.accounts.FindByCAEmail(ctx, ca.Name, ca.Email)
		if err == nil {
			return account, nil
		}
		if !errors.Is(err, ErrAccountNotFound) {
			return nil, fmt.Errorf("acme: find fallback account for %s: %w", ca.Name, err)
		}
	}
	return nil, fmt.Errorf("%w: no fallback account for ca %q", ErrNoAccount, ca.Name)
}

func (l *LegoIssuer) failover() *failoverRunner {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.runner == nil {
		l.runner = newFailoverRunner(l.cfg.Retry, l.cfg.Breaker, l.cfg.Now, l.cfg.Metrics)
	}
	return l.runner
}

func (l *LegoIssuer) accountIDForCA(name string) string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if id := l.accountIDs[name]; id != "" {
		return id
	}
	return l.cfg.AccountIDsByCA[name]
}

// SetAccountIDs records the accounts created at startup so fallback issuance
// can select the correct account for each CA.
func (l *LegoIssuer) SetAccountIDs(ids map[string]string) {
	copied := make(map[string]string, len(ids))
	for name, id := range ids {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(id) == "" {
			continue
		}
		copied[name] = id
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.accountIDs = copied
	l.cfg.AccountIDsByCA = copied
}

// Revoke implements Issuer. The current leaf PEM is supplied through
// Config.CertificatePEM because model.Certificate contains only metadata.
func (l *LegoIssuer) Revoke(ctx context.Context, cert *model.Certificate, reason RevocationReason) (err error) {
	ctx, _ = tracing.Start(ctx, "acme.revoke")
	revokeStart := time.Now()
	subject := ""
	if cert != nil {
		subject = cert.ID
	}
	tracing.Emit(ctx, tracing.LevelInfo, "acme.revoke.start",
		tracing.Str("cert_id", subject),
		tracing.Int("reason", int64(reason)),
	)
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "acme.revoke.error", err, tracing.Str("cert_id", subject))
		}
		tracing.End(ctx)
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if cert == nil {
		return fmt.Errorf("acme: revoke: nil certificate")
	}
	if l.cfg.CertificatePEM == nil {
		return ErrCertificateLoader
	}
	certPEM, err := l.cfg.CertificatePEM(ctx, cert.ID)
	if err != nil {
		return fmt.Errorf("acme: load certificate %s: %w", cert.ID, err)
	}
	account, err := l.revokeAccount(ctx, cert)
	if err != nil {
		return err
	}
	ca, err := l.cfg.caForAccount(account)
	if err != nil {
		return err
	}
	user, err := userFromStored(account)
	if err != nil {
		return err
	}
	client, err := l.newLegoClient(ca, user, certcrypto.EC256)
	if err != nil {
		return err
	}
	revocationReason := uint(reason)
	if err := client.Certificate.RevokeWithReason(certPEM, &revocationReason); err != nil {
		return fmt.Errorf("acme: revoke certificate %s: %w", cert.ID, err)
	}
	tracing.Emit(ctx, tracing.LevelInfo, "acme.revoke.done",
		tracing.Str("cert_id", cert.ID),
		tracing.Int("reason", int64(reason)),
		tracing.Dur("dur", time.Since(revokeStart)),
	)
	return nil
}

func (l *LegoIssuer) resolveIssueAccount(ctx context.Context, accountID string) (*StoredAccount, error) {
	if accountID != "" {
		account, err := l.accounts.Get(ctx, accountID)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrNoAccount, accountID, err)
		}
		return account, nil
	}
	if l.cfg.DefaultAccountID != "" {
		account, err := l.accounts.Get(ctx, l.cfg.DefaultAccountID)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrNoAccount, l.cfg.DefaultAccountID, err)
		}
		return account, nil
	}
	return l.defaultAccount(ctx)
}

func (l *LegoIssuer) defaultAccount(ctx context.Context) (*StoredAccount, error) {
	if l.cfg.DefaultAccountID != "" {
		account, err := l.accounts.Get(ctx, l.cfg.DefaultAccountID)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrNoAccount, l.cfg.DefaultAccountID, err)
		}
		return account, nil
	}
	ca, err := l.cfg.resolveCA("", "")
	if err != nil {
		return nil, err
	}
	if ca.Email == "" {
		return nil, fmt.Errorf("%w: default ca %q has no email", ErrNoAccount, ca.Name)
	}
	account, err := l.accounts.FindByCAEmail(ctx, ca.Name, ca.Email)
	if err != nil {
		return nil, fmt.Errorf("%w: %s/%s: %w", ErrNoAccount, ca.Name, ca.Email, err)
	}
	return account, nil
}

// revokeAccount picks the account that owns the certificate being revoked. With
// multiple CAs the caller supplies AccountForCertificate; otherwise the default
// account is used.
func (l *LegoIssuer) revokeAccount(ctx context.Context, cert *model.Certificate) (*StoredAccount, error) {
	if l.cfg.AccountForCertificate != nil {
		id, err := l.cfg.AccountForCertificate(ctx, cert)
		if err != nil {
			return nil, fmt.Errorf("acme: select revocation account: %w", err)
		}
		if id != "" {
			account, err := l.accounts.Get(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrNoAccount, id, err)
			}
			return account, nil
		}
	}
	return l.defaultAccount(ctx)
}

// newDNS01Adapter builds the lego DNS-01 adapter and attaches the DNS metrics
// hook when the configured ACME metrics implement dnsPresentMetrics (as
// *telemetry.Metrics does). Custom ACME-only hooks remain valid.
func (l *LegoIssuer) newDNS01Adapter(ctx context.Context, providerName string, provider dns.DNSProvider) *legoDNSProvider {
	var metrics dnsPresentMetrics
	if m, ok := l.cfg.Metrics.(dnsPresentMetrics); ok {
		metrics = m
	}
	return &legoDNSProvider{
		ctx:          ctx,
		provider:     provider,
		providerName: providerName,
		metrics:      metrics,
		timeout:      l.cfg.DNSPropagationTimeout,
		interval:     l.cfg.DNSPropagationInterval,
	}
}

func (l *LegoIssuer) configureChallenge(ctx context.Context, client *lego.Client, challengeType protocol.ChallengeType, providerName string) error {
	switch challengeType {
	case protocol.ChallengeDNS01:
		if l.cfg.DNSProviders == nil {
			return ErrNoDNSProvider
		}
		provider, err := l.cfg.DNSProviders.Resolve(ctx, providerName)
		if err != nil {
			return fmt.Errorf("acme: resolve DNS provider %q: %w", providerName, err)
		}
		if provider == nil {
			return fmt.Errorf("%w: %q", ErrNoDNSProvider, providerName)
		}
		adapter := l.newDNS01Adapter(ctx, providerName, provider)
		opts := []dns01.ChallengeOption{dns01.AddDNSTimeout(l.cfg.DNSPropagationTimeout)}
		if l.cfg.SkipDNSPropagationCheck {
			// PropagationWait(0, true) replaces lego's DNS pre-check with an
			// immediate success, so no external DNS queries are made.
			opts = append(opts, dns01.PropagationWait(0, true))
		}
		if err := client.Challenge.SetDNS01Provider(adapter, opts...); err != nil {
			return fmt.Errorf("acme: configure dns-01: %w", err)
		}
		return nil
	case protocol.ChallengeHTTP01:
		provider := http01.NewProviderServer(l.cfg.HTTP01Interface, l.cfg.HTTP01Port)
		if err := client.Challenge.SetHTTP01Provider(provider); err != nil {
			return fmt.Errorf("acme: configure http-01: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("%w: %s", ErrUnsupportedChallenge, challengeType)
	}
}

func (l *LegoIssuer) newLegoClient(ca CAConfig, user registration.User, keyType certcrypto.KeyType) (*lego.Client, error) {
	cfg := lego.NewConfig(user)
	cfg.CADirURL = ca.DirectoryURL
	cfg.UserAgent = l.cfg.UserAgent
	if l.cfg.HTTPClient != nil {
		cfg.HTTPClient = l.cfg.HTTPClient
	}
	cfg.Certificate.KeyType = keyType
	cfg.Certificate.Timeout = l.cfg.CertificateTimeout
	client, err := lego.NewClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("acme: create client for %s: %w", ca.Name, err)
	}
	return client, nil
}

func userFromStored(account *StoredAccount) (*legoUser, error) {
	if account == nil {
		return nil, ErrNoAccount
	}
	if account.KID == "" {
		return nil, fmt.Errorf("%w: account %s is not registered", ErrNoAccount, account.ID)
	}
	key, err := certcrypto.ParsePEMPrivateKey(account.PrivateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("acme: parse account key: %w", err)
	}
	reg := &registration.Resource{URI: account.KID}
	return &legoUser{email: account.Email, reg: reg, key: key}, nil
}

func accountFromStored(account *StoredAccount) *Account {
	if account == nil {
		return nil
	}
	return &Account{
		ID:           account.ID,
		CAName:       account.CAName,
		DirectoryURL: account.DirectoryURL,
		Email:        account.Email,
		KID:          account.KID,
	}
}

// encodeEABHMAC accepts either raw HMAC bytes or an already base64-encoded
// value (e.g. the contents of a ZeroSSL eab_hmac_file) and returns lego's
// required raw-url base64 encoding.
func encodeEABHMAC(hmac []byte) string {
	text := strings.TrimSpace(string(hmac))
	if text != "" && !strings.ContainsAny(text, " \t\r\n") {
		encodings := []*base64.Encoding{
			base64.RawURLEncoding,
			base64.URLEncoding,
			base64.RawStdEncoding,
			base64.StdEncoding,
		}
		for _, encoding := range encodings {
			if decoded, err := encoding.DecodeString(text); err == nil {
				return base64.RawURLEncoding.EncodeToString(decoded)
			}
		}
	}
	return base64.RawURLEncoding.EncodeToString(hmac)
}

func legoKeyType(keyType protocol.KeyType) (certcrypto.KeyType, error) {
	switch keyType {
	case "", protocol.KeyTypeECDSAP256:
		return certcrypto.EC256, nil
	case protocol.KeyTypeRSA2048:
		return certcrypto.RSA2048, nil
	case protocol.KeyTypeRSA4096:
		return certcrypto.RSA4096, nil
	default:
		return "", fmt.Errorf("acme: unsupported key type %q", keyType)
	}
}
