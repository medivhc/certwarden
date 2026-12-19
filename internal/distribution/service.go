// Package distribution implements the agent-facing certificate distribution
// plane: enrollment, refresh-token rotation, authorized certificate listing,
// sealed bundle delivery, installation reports, and renewal requests.
package distribution

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// Errors mapped to stable HTTP responses by the API layer.
var (
	ErrBadRequest  = errors.New("distribution: bad request")
	ErrNotGranted  = errors.New("distribution: domain not granted")
	ErrNotFound    = errors.New("distribution: certificate not found")
	ErrRevoked     = errors.New("distribution: certificate revoked")
	ErrExpired     = errors.New("distribution: certificate expired")
	ErrNotModified = errors.New("distribution: bundle not modified")
	ErrRateLimited = errors.New("distribution: renewal request rate limited")
)

const (
	DefaultRefreshTTL = 30 * 24 * time.Hour
	DefaultCooldown   = 24 * time.Hour
)

// BundleBuilder is implemented by *certrepo.Service.
type BundleBuilder interface {
	BuildBundle(ctx context.Context, certID string, recipient [32]byte) (*protocol.Bundle, error)
}

// TokenRefresher is implemented by *auth.Service.
type TokenRefresher interface {
	Refresh(ctx context.Context, refreshToken string, now time.Time) (*protocol.RefreshResponse, error)
	IssueAccessWithDomains(agent *model.Agent, domains []string, now time.Time) (string, time.Time, error)
	NewOpaqueToken(agentID, kind, familyID string, ttl time.Duration) (string, []byte, error)
}

// Options carries distribution policy values.
type Options struct {
	RefreshTTL    time.Duration
	RenewCooldown time.Duration
}

// Service implements the enrollment, certificate, and report APIs.
type Service struct {
	store  store.Store
	bundle BundleBuilder
	tokens TokenRefresher
	opts   Options
	now    func() time.Time
}

// New constructs a distribution service.
func New(s store.Store, bundle BundleBuilder, tokens TokenRefresher, opts Options) *Service {
	if opts.RefreshTTL <= 0 {
		opts.RefreshTTL = DefaultRefreshTTL
	}
	if opts.RenewCooldown <= 0 {
		opts.RenewCooldown = DefaultCooldown
	}
	return &Service{store: s, bundle: bundle, tokens: tokens, opts: opts, now: time.Now}
}

// SetClock is primarily useful for deterministic tests.
func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// Enroll implements the one-time public-key registration flow.
func (s *Service) Enroll(ctx context.Context, req protocol.EnrollRequest) (*protocol.EnrollResponse, error) {
	now := s.now().UTC()
	enrollToken := strings.TrimSpace(req.EnrollToken)
	if enrollToken == "" {
		return nil, fmt.Errorf("%w: enroll_token is required", ErrBadRequest)
	}
	signingPublic, err := auth.ParseSigningPublicKey(req.SigningPublicKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	signingPEM, err := auth.MarshalSigningPublicKey(signingPublic)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	encryptionPublic, err := auth.ParseEncryptionPublicKey(req.EncryptionPublicKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	agent, err := s.store.UseEnrollToken(ctx, auth.HashToken(enrollToken), strings.TrimSpace(req.Name), now)
	if err != nil {
		if errors.Is(err, store.ErrEnrollNameMismatch) {
			return nil, fmt.Errorf("%w: name does not match the enroll token", ErrBadRequest)
		}
		return nil, fmt.Errorf("%w: enroll token is invalid or expired", auth.ErrUnauthenticated)
	}
	encryptionEncoded := base64.RawURLEncoding.EncodeToString(encryptionPublic[:])
	if err := s.store.SetAgentKeys(ctx, agent.ID, signingPEM, encryptionEncoded, strings.TrimSpace(req.AgentVersion), now); err != nil {
		return nil, fmt.Errorf("distribution: store agent keys: %w", err)
	}
	familyID := newID("fam_")
	refreshToken, refreshHash, err := s.tokens.NewOpaqueToken(agent.ID, string(model.TokenRefresh), familyID, s.opts.RefreshTTL)
	if err != nil {
		return nil, err
	}
	if err := s.store.CreateToken(ctx, &model.AgentToken{
		ID:        newID("tok_"),
		AgentID:   agent.ID,
		Kind:      model.TokenRefresh,
		FamilyID:  familyID,
		TokenHash: refreshHash,
		ExpiresAt: now.Add(s.opts.RefreshTTL),
		CreatedAt: now,
	}); err != nil {
		return nil, fmt.Errorf("distribution: store refresh token: %w", err)
	}
	grants, err := s.store.ListGrants(ctx, agent.ID)
	if err != nil {
		return nil, fmt.Errorf("distribution: list grants: %w", err)
	}
	access, expires, err := s.tokens.IssueAccessWithDomains(agent, grants, now)
	if err != nil {
		return nil, err
	}
	return &protocol.EnrollResponse{
		AgentID:         agent.ID,
		RefreshToken:    refreshToken,
		AccessToken:     access,
		AccessExpiresAt: expires,
		ServerTime:      now,
	}, nil
}

// Refresh rotates the refresh token.
func (s *Service) Refresh(ctx context.Context, req protocol.RefreshRequest) (*protocol.RefreshResponse, error) {
	if strings.TrimSpace(req.RefreshToken) == "" {
		return nil, fmt.Errorf("%w: refresh_token is required", auth.ErrUnauthenticated)
	}
	return s.tokens.Refresh(ctx, req.RefreshToken, s.now().UTC())
}

// ListForAgent lists only certificates whose complete SAN set is covered by
// the agent's grants.
func (s *Service) ListForAgent(ctx context.Context, agentID, domain string) ([]protocol.CertificateMeta, error) {
	agent, grants, err := s.subject(ctx, agentID)
	if err != nil {
		return nil, err
	}
	_ = agent
	if len(grants) == 0 {
		return []protocol.CertificateMeta{}, nil
	}
	now := s.now().UTC()
	var candidates []*model.Certificate
	if domain = strings.TrimSpace(domain); domain != "" {
		if !covered(grants, domain) {
			return nil, fmt.Errorf("%w: %s", ErrNotGranted, domain)
		}
		candidates, err = s.store.FindCertificatesForName(ctx, domain)
		if err != nil {
			return nil, fmt.Errorf("distribution: find certificates: %w", err)
		}
	} else {
		candidates, err = s.store.ListCertificates(ctx)
		if err != nil {
			return nil, fmt.Errorf("distribution: list certificates: %w", err)
		}
	}
	out := make([]protocol.CertificateMeta, 0, len(candidates))
	seen := map[string]bool{}
	for _, cert := range candidates {
		if cert == nil || seen[cert.ID] || cert.Status != model.CertificateActive || !cert.NotAfter.After(now) || cert.CurrentVersion <= 0 {
			continue
		}
		names, err := s.store.ListCertificateNames(ctx, cert.ID)
		if err != nil {
			return nil, fmt.Errorf("distribution: list names: %w", err)
		}
		if !auth.Authorized(grants, names) {
			continue
		}
		seen[cert.ID] = true
		out = append(out, certificateMeta(cert, names))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// BundleForAgent returns the sealed bundle for an authorized certificate.
func (s *Service) BundleForAgent(ctx context.Context, agentID, certID, etag string) (*protocol.Bundle, string, error) {
	agent, cert, err := s.authorizedCertificate(ctx, agentID, certID)
	if err != nil {
		return nil, "", err
	}
	currentETag := bundleETag(cert)
	if etag != "" && etag == currentETag {
		return nil, currentETag, ErrNotModified
	}
	recipient, err := auth.ParseEncryptionPublicKey(agent.EncryptionPublicKey)
	if err != nil {
		return nil, "", fmt.Errorf("distribution: agent encryption key: %w", err)
	}
	bundle, err := s.bundle.BuildBundle(ctx, certID, recipient)
	if err != nil {
		return nil, "", fmt.Errorf("distribution: build bundle: %w", err)
	}
	return bundle, currentETag, nil
}

// RecordReport stores an installation/reload observation and touches the
// agent's last-seen timestamp.
func (s *Service) RecordReport(ctx context.Context, agentID string, report protocol.AgentReport) error {
	now := s.now().UTC()
	if report.CertificateID == "" {
		return fmt.Errorf("%w: certificate_id is required", ErrBadRequest)
	}
	if !protocol.ValidReloadStatus(report.ReloadStatus) {
		return fmt.Errorf("%w: unsupported reload_status %q", ErrBadRequest, report.ReloadStatus)
	}
	if report.Version <= 0 {
		return fmt.Errorf("%w: version must be positive", ErrBadRequest)
	}
	fingerprint := strings.ToLower(strings.TrimSpace(report.FingerprintSHA256))
	if fingerprint == "" {
		return fmt.Errorf("%w: fingerprint_sha256 is required", ErrBadRequest)
	}
	if report.InstalledAt.IsZero() {
		return fmt.Errorf("%w: installed_at is required", ErrBadRequest)
	}
	if _, _, err := s.authorizedCertificate(ctx, agentID, report.CertificateID); err != nil {
		return err
	}
	versions, err := s.store.ListVersions(ctx, report.CertificateID)
	if err != nil {
		return fmt.Errorf("distribution: list versions: %w", err)
	}
	matched := false
	for _, version := range versions {
		if version.Version != report.Version {
			continue
		}
		matched = true
		if !strings.EqualFold(version.FingerprintSHA256, fingerprint) {
			return fmt.Errorf("%w: fingerprint_sha256 does not match certificate version %d", ErrBadRequest, report.Version)
		}
		break
	}
	if !matched {
		return fmt.Errorf("%w: certificate version %d is unknown", ErrBadRequest, report.Version)
	}
	if err := s.store.RecordReport(ctx, &model.AgentReport{
		AgentID:           agentID,
		CertificateID:     report.CertificateID,
		Version:           report.Version,
		FingerprintSHA256: fingerprint,
		InstalledAt:       report.InstalledAt.UTC(),
		LastSeenAt:        now,
		ReloadStatus:      report.ReloadStatus,
		ReloadError:       report.ReloadError,
	}); err != nil {
		return fmt.Errorf("distribution: record report: %w", err)
	}
	if err := s.store.TouchAgent(ctx, agentID, now); err != nil {
		return fmt.Errorf("distribution: touch agent: %w", err)
	}
	return nil
}

// RequestRenewal schedules an early renewal once per cooldown window.
//
// daysLeft is advisory and intentionally ignored: the server derives the
// remaining lifetime from the stored certificate. Trusting the agent hint let
// a caller claim days_left=1 for a healthy certificate and bypass the cooldown,
// producing an unlimited stream of ACME orders. The critical bypass is limited
// to certificates that the server itself sees at <= 7 days, matching the
// renewal failure/alert severity boundary.
func (s *Service) RequestRenewal(ctx context.Context, agentID, certID, reason string, daysLeft int) (*protocol.RenewalResponse, error) {
	_, cert, err := s.authorizedCertificate(ctx, agentID, certID)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	daysLeft = int(math.Ceil(cert.NotAfter.Sub(now).Hours() / 24))
	active, err := s.store.GetActiveRenewal(ctx, certID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("distribution: active renewal: %w", err)
	}
	if active != nil {
		return &protocol.RenewalResponse{RenewalID: active.ID, Status: string(active.Status)}, nil
	}
	history, err := s.store.ListRenewals(ctx, certID)
	if err != nil {
		return nil, fmt.Errorf("distribution: renewal history: %w", err)
	}
	if len(history) > 0 && now.Sub(history[0].CreatedAt) < s.opts.RenewCooldown && daysLeft > 7 {
		return nil, ErrRateLimited
	}
	renewal := &model.Renewal{
		ID:            newID("ren_"),
		CertificateID: certID,
		Trigger:       model.RenewalTriggerAgent,
		Status:        model.RenewalScheduled,
		ScheduledAt:   now,
		CreatedAt:     now,
	}
	if err := s.store.CreateRenewal(ctx, renewal); err != nil {
		if active, getErr := s.store.GetActiveRenewal(ctx, certID); getErr == nil && active != nil {
			return &protocol.RenewalResponse{RenewalID: active.ID, Status: string(active.Status)}, nil
		}
		return nil, fmt.Errorf("distribution: schedule renewal: %w", err)
	}
	_ = reason
	return &protocol.RenewalResponse{RenewalID: renewal.ID, Status: string(renewal.Status)}, nil
}

// Agent validation helpers.

func (s *Service) subject(ctx context.Context, agentID string) (*model.Agent, []string, error) {
	agent, err := s.store.GetAgent(ctx, agentID)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: agent", auth.ErrUnauthenticated)
	}
	if agent.Status != model.AgentActive {
		return nil, nil, auth.ErrAgentRevoked
	}
	grants, err := s.store.ListGrants(ctx, agentID)
	if err != nil {
		return nil, nil, fmt.Errorf("distribution: list grants: %w", err)
	}
	return agent, grants, nil
}

func (s *Service) authorizedCertificate(ctx context.Context, agentID, certID string) (*model.Agent, *model.Certificate, error) {
	agent, grants, err := s.subject(ctx, agentID)
	if err != nil {
		return nil, nil, err
	}
	cert, err := s.store.GetCertificate(ctx, certID)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: certificate", ErrNotFound)
	}
	switch cert.Status {
	case model.CertificateRevoked:
		return nil, nil, ErrRevoked
	case model.CertificateActive:
	default:
		return nil, nil, ErrNotFound
	}
	if !cert.NotAfter.After(s.now().UTC()) {
		return nil, nil, ErrExpired
	}
	names, err := s.store.ListCertificateNames(ctx, certID)
	if err != nil {
		return nil, nil, fmt.Errorf("distribution: list names: %w", err)
	}
	if !auth.Authorized(grants, names) {
		return nil, nil, fmt.Errorf("%w: %s", ErrNotGranted, cert.PrimaryDomain)
	}
	if cert.CurrentVersion <= 0 {
		return nil, nil, fmt.Errorf("%w: certificate has no current version", ErrNotFound)
	}
	return agent, cert, nil
}

func covered(grants []string, name string) bool {
	for _, grant := range grants {
		if auth.Covers(grant, name) {
			return true
		}
	}
	return false
}

func certificateMeta(cert *model.Certificate, names []string) protocol.CertificateMeta {
	return protocol.CertificateMeta{
		ID:                cert.ID,
		PrimaryDomain:     cert.PrimaryDomain,
		Names:             append([]string{}, names...),
		Issuer:            cert.Issuer,
		NotBefore:         cert.NotBefore.UTC(),
		NotAfter:          cert.NotAfter.UTC(),
		CurrentVersion:    cert.CurrentVersion,
		FingerprintSHA256: cert.FingerprintSHA256,
		BundleETag:        bundleETag(cert),
	}
}

func bundleETag(cert *model.Certificate) string {
	return fmt.Sprintf("\"v%d-%s\"", cert.CurrentVersion, cert.FingerprintSHA256)
}

func newID(prefix string) string {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return prefix + hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	}
	return prefix + hex.EncodeToString(raw)
}
