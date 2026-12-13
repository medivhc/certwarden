package integration

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/agent"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/distribution"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func seedDistributionCertificate(t *testing.T, env *distributionEnv, names []string, notAfter time.Time) *model.Certificate {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	result, err := newIssueResult(names, now.Add(-time.Hour), notAfter)
	if err != nil {
		t.Fatalf("issue result: %v", err)
	}
	cert, err := env.fixture.repo.SaveIssued(context.Background(), result, certrepo.IssueMeta{
		PrimaryDomain: names[0],
		Names:         names,
		KeyType:       protocol.KeyTypeECDSAP256,
	})
	if err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}
	return cert
}

func failActiveRenewal(t *testing.T, env *distributionEnv, certID string) {
	t.Helper()
	ctx := context.Background()
	active, err := env.fixture.store.GetActiveRenewal(ctx, certID)
	if err != nil {
		t.Fatalf("GetActiveRenewal: %v", err)
	}
	active.Status = model.RenewalFailed
	active.Error = "test"
	if err := env.fixture.store.UpdateRenewal(ctx, active); err != nil {
		t.Fatalf("UpdateRenewal: %v", err)
	}
}

// TestAgentRenewalCooldownUsesServerDerivedExpiry proves the agent cannot use
// the advisory days_left field to bypass the per-certificate cooldown for a
// certificate the server still sees well outside the 7-day critical window.
func TestAgentRenewalCooldownUsesServerDerivedExpiry(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()
	client, _, enrolled := enrollAgent(t, env, "renew-node", []string{"*.example.com"})
	client.SetRetryPolicy(0, time.Millisecond, time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cert := seedDistributionCertificate(t, env, []string{"renew.example.com"}, time.Now().UTC().Add(20*24*time.Hour))
	if _, err := env.dist.RequestRenewal(ctx, enrolled.AgentID, cert.ID, "agent", 1); err != nil {
		t.Fatalf("first RequestRenewal: %v", err)
	}
	failActiveRenewal(t, env, cert.ID)

	if _, err := env.dist.RequestRenewal(ctx, enrolled.AgentID, cert.ID, "agent", 1); !errors.Is(err, distribution.ErrRateLimited) {
		t.Fatalf("second RequestRenewal error = %v, want ErrRateLimited", err)
	}

	// The HTTP contract must surface the same decision as 429.
	err := client.RequestRenewal(ctx, cert.ID, 1)
	var httpErr *agent.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("HTTP RequestRenewal error = %v, want 429", err)
	}
}

// TestAgentRenewalCriticalBypassUsesServerDerivedExpiry keeps the intended
// <=7-day bypass while proving a claimed healthy remainder cannot remove it.
func TestAgentRenewalCriticalBypassUsesServerDerivedExpiry(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()
	_, _, enrolled := enrollAgent(t, env, "critical-renew-node", []string{"*.example.com"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cert := seedDistributionCertificate(t, env, []string{"critical.example.com"}, time.Now().UTC().Add(5*24*time.Hour))
	if _, err := env.dist.RequestRenewal(ctx, enrolled.AgentID, cert.ID, "agent", 90); err != nil {
		t.Fatalf("first critical RequestRenewal: %v", err)
	}
	failActiveRenewal(t, env, cert.ID)
	if _, err := env.dist.RequestRenewal(ctx, enrolled.AgentID, cert.ID, "agent", 90); err != nil {
		t.Fatalf("critical renewal request should bypass cooldown: %v", err)
	}
}
