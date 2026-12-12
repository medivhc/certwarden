package auth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	key, err := cryptox.GenerateSigningKey()
	if err != nil {
		t.Fatalf("GenerateSigningKey: %v", err)
	}
	keyring, err := NewKeyring(key)
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return NewService(nil, keyring, 15*time.Minute, 2*time.Minute)
}

func TestAccessTokenRoundTripExpiryAndTampering(t *testing.T) {
	service := newTestService(t)
	agent := &model.Agent{ID: "agt_test", Status: model.AgentActive}
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	token, expires, err := service.IssueAccessWithDomains(agent, []string{"example.com"}, now)
	if err != nil {
		t.Fatalf("IssueAccessWithDomains: %v", err)
	}
	if !strings.HasPrefix(token, AccessTokenPrefix) {
		t.Fatalf("token %q does not carry the access-token prefix", token)
	}
	if !expires.Equal(now.Add(15 * time.Minute)) {
		t.Fatalf("expires = %s, want %s", expires, now.Add(15*time.Minute))
	}

	claims, err := service.VerifyAccess(token, now)
	if err != nil {
		t.Fatalf("VerifyAccess: %v", err)
	}
	if claims.Subject != agent.ID || claims.Issuer != issuer || claims.Audience != audience {
		t.Fatalf("claims = %+v", claims)
	}
	if len(claims.Domains) != 1 || claims.Domains[0] != "example.com" {
		t.Fatalf("domains = %+v", claims.Domains)
	}
	if claims.ExpiresAt != expires.Unix() {
		t.Fatalf("claims.exp = %d, want %d", claims.ExpiresAt, expires.Unix())
	}

	// The clock skew allows a short grace period, but not an unlimited one.
	if _, err := service.VerifyAccess(token, expires.Add(time.Minute)); err != nil {
		t.Fatalf("VerifyAccess within skew: %v", err)
	}
	if _, err := service.VerifyAccess(token, expires.Add(3*time.Minute)); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expired VerifyAccess error = %v, want ErrTokenExpired", err)
	}

	parts := strings.Split(strings.TrimPrefix(token, AccessTokenPrefix), ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts", len(parts))
	}
	signature := []byte(parts[2])
	if signature[0] == 'A' {
		signature[0] = 'B'
	} else {
		signature[0] = 'A'
	}
	tampered := AccessTokenPrefix + parts[0] + "." + parts[1] + "." + string(signature)
	if _, err := service.VerifyAccess(tampered, now); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("tampered VerifyAccess error = %v, want ErrUnauthenticated", err)
	}
}

func TestRequestSignatureRejectsReplayTamperingAndClockSkew(t *testing.T) {
	service := newTestService(t)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	publicPEM, err := MarshalSigningPublicKey(public)
	if err != nil {
		t.Fatalf("MarshalSigningPublicKey: %v", err)
	}
	agent := &model.Agent{ID: "agt_pop", Status: model.AgentActive, SigningPublicKey: publicPEM}
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	body := []byte(`{"certificate_id":"cert_1"}`)

	newRequest := func() *http.Request {
		req, err := http.NewRequest(http.MethodPost, "https://warden.example.com/v1/agent/reports?x=1", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		return req
	}

	req := newRequest()
	if err := SignRequest(req, agent.ID, private, body, now); err != nil {
		t.Fatalf("SignRequest: %v", err)
	}
	if err := service.VerifyRequestSignature(agent, req, body, now); err != nil {
		t.Fatalf("VerifyRequestSignature: %v", err)
	}
	if err := service.VerifyRequestSignature(agent, req, body, now); !errors.Is(err, ErrNonceReused) {
		t.Fatalf("replayed request error = %v, want ErrNonceReused", err)
	}

	bodyTampered := newRequest()
	if err := SignRequest(bodyTampered, agent.ID, private, body, now); err != nil {
		t.Fatalf("SignRequest body tamper: %v", err)
	}
	if err := service.VerifyRequestSignature(agent, bodyTampered, []byte("different"), now); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("body tamper error = %v, want ErrBadSignature", err)
	}

	stale := newRequest()
	if err := SignRequest(stale, agent.ID, private, body, now.Add(-10*time.Minute)); err != nil {
		t.Fatalf("SignRequest stale: %v", err)
	}
	if err := service.VerifyRequestSignature(agent, stale, body, now); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("stale request error = %v, want ErrBadSignature", err)
	}
}

func TestRevokedAgentCannotIssueOrVerify(t *testing.T) {
	service := newTestService(t)
	now := time.Now().UTC()
	revoked := &model.Agent{ID: "agt_revoked", Status: model.AgentRevoked}
	if _, _, err := service.IssueAccess(revoked, now); !errors.Is(err, ErrAgentRevoked) {
		t.Fatalf("IssueAccess revoked error = %v, want ErrAgentRevoked", err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://warden.example.com/v1/agent/certificates", nil)
	if err := service.VerifyRequestSignature(revoked, req, nil, now); !errors.Is(err, ErrAgentRevoked) {
		t.Fatalf("VerifyRequestSignature revoked error = %v, want ErrAgentRevoked", err)
	}
}

func TestFileKeyringCreatesAndSelectsNewestKey(t *testing.T) {
	dir := t.TempDir()
	keyring, err := LoadOrCreateKeyring(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateKeyring: %v", err)
	}
	firstKID := keyring.ActiveKID()
	firstPath := filepath.Join(dir, firstKID+".key")
	if _, err := os.Stat(firstPath); err != nil {
		t.Fatalf("generated key file: %v", err)
	}

	second, err := cryptox.GenerateSigningKey()
	if err != nil {
		t.Fatalf("GenerateSigningKey: %v", err)
	}
	data, err := cryptox.MarshalSigningKey(second)
	if err != nil {
		t.Fatalf("MarshalSigningKey: %v", err)
	}
	secondPath := filepath.Join(dir, second.KID+".key")
	if err := os.WriteFile(secondPath, data, 0o600); err != nil {
		t.Fatalf("write second key: %v", err)
	}
	oldTime := time.Now().Add(-time.Hour)
	newTime := time.Now().Add(time.Hour)
	if err := os.Chtimes(firstPath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes first key: %v", err)
	}
	if err := os.Chtimes(secondPath, newTime, newTime); err != nil {
		t.Fatalf("chtimes second key: %v", err)
	}

	rotated, err := LoadOrCreateKeyring(dir)
	if err != nil {
		t.Fatalf("reload keyring: %v", err)
	}
	if rotated.ActiveKID() != second.KID {
		t.Fatalf("active kid = %q, want newest %q", rotated.ActiveKID(), second.KID)
	}
	if _, err := rotated.VerificationKey(context.Background(), firstKID); err != nil {
		t.Fatalf("old key should remain verifiable: %v", err)
	}
}
