package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// Authentication errors returned by the token service and HTTP middleware.
var (
	ErrUnauthenticated = errors.New("auth: unauthenticated")
	ErrTokenExpired    = errors.New("auth: access token expired")
	ErrBadSignature    = errors.New("auth: bad request signature")
	ErrNonceReused     = errors.New("auth: nonce already used")
	ErrAgentRevoked    = errors.New("auth: agent is revoked")
)

const (
	issuer   = "certwarden"
	audience = "warden-server"
	// AccessTokenPrefix makes access tokens recognizable in logs without
	// revealing their contents.
	AccessTokenPrefix = "cwa_"
	enrollPrefix      = "cwe_"
	refreshPrefix     = "cwr_"
	nonceTTL          = 10 * time.Minute
)

type tokenHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid"`
}

type accessPayload struct {
	Claims
}

// NewOpaqueToken returns a high-entropy token and its SHA-256 hash. The
// plaintext is shown to the caller once; only the hash is persisted.
func NewOpaqueToken(agentID, kind, familyID string, ttl time.Duration) (string, []byte, error) {
	if agentID == "" {
		return "", nil, fmt.Errorf("auth: token requires an agent id")
	}
	if ttl <= 0 {
		return "", nil, fmt.Errorf("auth: token ttl must be positive")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("auth: generate token: %w", err)
	}
	prefix := refreshPrefix
	if model.TokenKind(kind) == model.TokenEnroll {
		prefix = enrollPrefix
	}
	plain := prefix + base64.RawURLEncoding.EncodeToString(raw)
	return plain, HashToken(plain), nil
}

// HashToken returns the stable SHA-256 hash persisted for an opaque token.
func HashToken(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

// IssueAccess implements TokenService.
func (s *Service) IssueAccess(agent *model.Agent, now time.Time) (string, time.Time, error) {
	return s.issueAccess(agent, nil, now)
}

// IssueAccessWithDomains issues an access token carrying a domain snapshot.
// Authorization is always re-checked against the database grants.
func (s *Service) IssueAccessWithDomains(agent *model.Agent, domains []string, now time.Time) (string, time.Time, error) {
	return s.issueAccess(agent, domains, now)
}

func (s *Service) issueAccess(agent *model.Agent, domains []string, now time.Time) (string, time.Time, error) {
	if s == nil || s.keys == nil {
		return "", time.Time{}, fmt.Errorf("auth: signing keys are not configured")
	}
	if agent == nil || agent.ID == "" {
		return "", time.Time{}, fmt.Errorf("auth: agent is required")
	}
	if agent.Status == model.AgentRevoked {
		return "", time.Time{}, ErrAgentRevoked
	}
	now = now.UTC()
	kid, private, err := s.keys.ActiveSigningKey(context.Background())
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: active signing key: %w", err)
	}
	expires := now.Add(s.accessTTL)
	jti, _, err := NewOpaqueToken(agent.ID, "access", "", time.Minute)
	if err != nil {
		return "", time.Time{}, err
	}
	header := tokenHeader{Alg: "EdDSA", Typ: "JWT", Kid: kid}
	payload := accessPayload{Claims: Claims{
		Issuer:    issuer,
		Subject:   agent.ID,
		Audience:  audience,
		Scope:     []string{"cert:list", "cert:read", "cert:report", "cert:renew-request"},
		Domains:   append([]string(nil), domains...),
		IssuedAt:  now.Unix(),
		ExpiresAt: expires.Unix(),
		TokenID:   strings.TrimPrefix(jti, refreshPrefix),
	}}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", time.Time{}, err
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", time.Time{}, err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(payloadJSON)
	signature := ed25519.Sign(private, []byte(signingInput))
	return AccessTokenPrefix + signingInput + "." + base64.RawURLEncoding.EncodeToString(signature), expires, nil
}

// VerifyAccess implements TokenService.
func (s *Service) VerifyAccess(token string, now time.Time) (*Claims, error) {
	if s == nil || s.keys == nil {
		return nil, fmt.Errorf("auth: signing keys are not configured")
	}
	token = strings.TrimSpace(token)
	token = strings.TrimPrefix(token, AccessTokenPrefix)
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrUnauthenticated
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrUnauthenticated
	}
	var header tokenHeader
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return nil, ErrUnauthenticated
	}
	if header.Alg != "EdDSA" || header.Typ != "JWT" || header.Kid == "" {
		return nil, ErrUnauthenticated
	}
	key, err := s.keys.VerificationKey(context.Background(), header.Kid)
	if err != nil {
		return nil, fmt.Errorf("%w: unknown signing key", ErrUnauthenticated)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(signature) != ed25519.SignatureSize {
		return nil, ErrUnauthenticated
	}
	if !ed25519.Verify(key, []byte(parts[0]+"."+parts[1]), signature) {
		return nil, ErrUnauthenticated
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrUnauthenticated
	}
	var payload accessPayload
	if err := json.Unmarshal(payloadJSON, &payload); err != nil {
		return nil, ErrUnauthenticated
	}
	claims := payload.Claims
	if claims.Issuer != issuer || claims.Audience != audience || claims.Subject == "" {
		return nil, ErrUnauthenticated
	}
	now = now.UTC()
	skew := s.clockSkew
	if skew <= 0 {
		skew = 2 * time.Minute
	}
	if now.After(time.Unix(claims.ExpiresAt, 0).Add(skew)) {
		return nil, ErrTokenExpired
	}
	if time.Unix(claims.IssuedAt, 0).After(now.Add(skew)) {
		return nil, ErrUnauthenticated
	}
	if claims.ExpiresAt <= claims.IssuedAt {
		return nil, ErrUnauthenticated
	}
	return &claims, nil
}

// NewOpaqueToken implements TokenService.
func (s *Service) NewOpaqueToken(agentID, kind, familyID string, ttl time.Duration) (string, []byte, error) {
	return NewOpaqueToken(agentID, kind, familyID, ttl)
}

// VerifyRequestSignature implements TokenService.
func (s *Service) VerifyRequestSignature(agent *model.Agent, r *http.Request, body []byte, now time.Time) error {
	if agent == nil {
		return ErrUnauthenticated
	}
	if agent.Status == model.AgentRevoked {
		return ErrAgentRevoked
	}
	timestamp := strings.TrimSpace(r.Header.Get("X-CW-Timestamp"))
	nonce := strings.TrimSpace(r.Header.Get("X-CW-Nonce"))
	signature := strings.TrimSpace(r.Header.Get("X-CW-Signature"))
	if timestamp == "" || nonce == "" || signature == "" {
		return ErrBadSignature
	}
	ts, err := parseInt64(timestamp)
	if err != nil {
		return ErrBadSignature
	}
	now = now.UTC()
	skew := s.clockSkew
	if skew <= 0 {
		skew = 2 * time.Minute
	}
	if delta := now.Sub(time.Unix(ts, 0)); delta > skew || delta < -skew {
		return ErrBadSignature
	}
	public, err := ParseSigningPublicKey(agent.SigningPublicKey)
	if err != nil {
		return fmt.Errorf("%w: agent signing key", ErrBadSignature)
	}
	sig, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	canonical := CanonicalRequest(r, timestamp, nonce, body)
	if !ed25519.Verify(public, []byte(canonical), sig) {
		return ErrBadSignature
	}
	if !s.rememberNonce(agent.ID, nonce, now) {
		return ErrNonceReused
	}
	return nil
}

// CanonicalRequest builds the CW1 proof-of-possession string from DESIGN §6.4.
func CanonicalRequest(r *http.Request, timestamp, nonce string, body []byte) string {
	path := "/"
	if r != nil && r.URL != nil {
		path = r.URL.RequestURI()
	}
	sum := sha256.Sum256(body)
	return strings.Join([]string{
		"CW1",
		strings.ToUpper(r.Method),
		path,
		timestamp,
		nonce,
		hex.EncodeToString(sum[:]),
	}, "\n")
}

// SignRequest adds the CW1 proof-of-possession headers to an outgoing request.
func SignRequest(r *http.Request, agentID string, key ed25519.PrivateKey, body []byte, now time.Time) error {
	if r == nil || len(key) != ed25519.PrivateKeySize {
		return fmt.Errorf("auth: signing key is required")
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Errorf("auth: nonce: %w", err)
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	timestamp := fmt.Sprintf("%d", now.UTC().Unix())
	canonical := CanonicalRequest(r, timestamp, nonce, body)
	signature := base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(canonical)))
	r.Header.Set("X-CW-Agent", agentID)
	r.Header.Set("X-CW-Timestamp", timestamp)
	r.Header.Set("X-CW-Nonce", nonce)
	r.Header.Set("X-CW-Signature", signature)
	return nil
}

// ParseSigningPublicKey accepts the PEM form used by enrollment.
func ParseSigningPublicKey(value string) (ed25519.PublicKey, error) {
	block, _ := pem.Decode([]byte(value))
	if block == nil {
		return nil, fmt.Errorf("auth: signing key is not PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("auth: parse signing key: %w", err)
	}
	public, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("auth: signing key is not Ed25519")
	}
	return public, nil
}

// MarshalSigningPublicKey renders an Ed25519 public key as PKIX PEM.
func MarshalSigningPublicKey(public ed25519.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		return "", fmt.Errorf("auth: marshal signing key: %w", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), nil
}

// ParseEncryptionPublicKey decodes the base64url X25519 key sent at enrollment.
func ParseEncryptionPublicKey(value string) ([32]byte, error) {
	var key [32]byte
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(value))
	}
	if err != nil {
		return key, fmt.Errorf("auth: decode encryption key: %w", err)
	}
	if len(raw) != len(key) {
		return key, fmt.Errorf("auth: encryption key must be %d bytes", len(key))
	}
	copy(key[:], raw)
	return key, nil
}

// Refresh rotates a refresh token and returns a new token pair.
func (s *Service) Refresh(ctx context.Context, refreshToken string, now time.Time) (*protocol.RefreshResponse, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("auth: store is not configured")
	}
	if strings.TrimSpace(refreshToken) == "" {
		return nil, ErrUnauthenticated
	}
	now = now.UTC()
	plain, newHash, err := NewOpaqueToken("pending", string(model.TokenRefresh), "", time.Minute)
	if err != nil {
		return nil, err
	}
	agent, err := s.store.RotateRefreshToken(ctx, HashToken(strings.TrimSpace(refreshToken)), newHash, now)
	if err != nil {
		return nil, ErrUnauthenticated
	}
	access, expires, err := s.IssueAccess(agent, now)
	if err != nil {
		return nil, err
	}
	return &protocol.RefreshResponse{
		RefreshToken:    plain,
		AccessToken:     access,
		AccessExpiresAt: expires,
		ServerTime:      now,
	}, nil
}

func (s *Service) rememberNonce(agentID, nonce string, now time.Time) bool {
	key := agentID + "\x00" + nonce
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nonces == nil {
		s.nonces = make(map[string]time.Time)
	}
	for k, exp := range s.nonces {
		if !exp.After(now) {
			delete(s.nonces, k)
		}
	}
	if exp, ok := s.nonces[key]; ok && exp.After(now) {
		return false
	}
	s.nonces[key] = now.Add(nonceTTL)
	return true
}

func parseInt64(value string) (int64, error) {
	var out int64
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("not an integer")
		}
		out = out*10 + int64(r-'0')
	}
	if value == "" {
		return 0, fmt.Errorf("empty")
	}
	return out, nil
}
