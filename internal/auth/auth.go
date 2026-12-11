// Package auth implements access-token validation, request proof-of-possession,
// and domain-grant checks.
package auth

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"time"

	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// Claims is the EdDSA access-token payload.
type Claims struct {
	Issuer    string   `json:"iss"`
	Subject   string   `json:"sub"`
	Audience  string   `json:"aud"`
	Scope     []string `json:"scope"`
	Domains   []string `json:"domains"`
	IssuedAt  int64    `json:"iat"`
	ExpiresAt int64    `json:"exp"`
	TokenID   string   `json:"jti"`
}

// TokenService issues and verifies access tokens and opaque refresh tokens.
type TokenService interface {
	IssueAccess(agent *model.Agent, now time.Time) (token string, expiresAt time.Time, err error)
	VerifyAccess(token string, now time.Time) (*Claims, error)
	NewOpaqueToken(agentID, kind, familyID string, ttl time.Duration) (plain string, hash []byte, err error)
	VerifyRequestSignature(agent *model.Agent, r *http.Request, body []byte, now time.Time) error
}

// SigningKeySource resolves the active signing key and verification keys by kid.
type SigningKeySource interface {
	ActiveSigningKey(ctx context.Context) (kid string, private ed25519.PrivateKey, err error)
	VerificationKey(ctx context.Context, kid string) (ed25519.PublicKey, error)
}

// Service is the production TokenService.
type Service struct {
	store     store.Store
	keys      SigningKeySource
	accessTTL time.Duration
	clockSkew time.Duration
	now       func() time.Time
}

// NewService constructs a TokenService.
func NewService(s store.Store, keys SigningKeySource, accessTTL, clockSkew time.Duration) *Service {
	return &Service{
		store:     s,
		keys:      keys,
		accessTTL: accessTTL,
		clockSkew: clockSkew,
		now:       time.Now,
	}
}

// IssueAccess implements TokenService.
func (s *Service) IssueAccess(agent *model.Agent, now time.Time) (string, time.Time, error) {
	return "", time.Time{}, errs.ErrNotImplemented
}

// VerifyAccess implements TokenService.
func (s *Service) VerifyAccess(token string, now time.Time) (*Claims, error) {
	return nil, errs.ErrNotImplemented
}

// NewOpaqueToken implements TokenService.
func (s *Service) NewOpaqueToken(agentID, kind, familyID string, ttl time.Duration) (string, []byte, error) {
	return "", nil, errs.ErrNotImplemented
}

// VerifyRequestSignature implements TokenService.
func (s *Service) VerifyRequestSignature(agent *model.Agent, r *http.Request, body []byte, now time.Time) error {
	return errs.ErrNotImplemented
}

// Refresh rotates a refresh token and returns a new token pair.
func (s *Service) Refresh(ctx context.Context, refreshToken string, now time.Time) (*protocol.RefreshResponse, error) {
	return nil, errs.ErrNotImplemented
}
