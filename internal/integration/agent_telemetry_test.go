package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/dashboard"
	"github.com/medivhc/certwarden/internal/inventory"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/telemetry"
)

// TestAgentTelemetryFollowsRevocation exercises the production inventory
// projection against real SQLite: serve refreshes it on the dashboard cadence,
// so agent totals and last-seen series must track enrollment, the newest
// report, and revocation without leaving stale /metrics labels behind.
func TestAgentTelemetryFollowsRevocation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := f.now

	onlineSeen := now.Add(-3 * time.Minute)
	reportSeen := now.Add(-1 * time.Minute)
	neverCreated := now.Add(-30 * time.Minute)
	retiredSeen := now.Add(-5 * time.Minute)
	alreadyRevokedSeen := now.Add(-2 * time.Hour)

	online := &model.Agent{
		ID: "agt_online", Name: "edge-online", Status: model.AgentActive,
		Version: "v1.0.0", CreatedAt: now.Add(-24 * time.Hour), LastSeenAt: &onlineSeen,
	}
	reporter := &model.Agent{
		ID: "agt_report", Name: "edge-report", Status: model.AgentActive,
		Version: "v1.0.0", CreatedAt: now.Add(-2 * time.Hour),
	}
	never := &model.Agent{
		ID: "agt_never", Name: "edge-never", Status: model.AgentActive,
		CreatedAt: neverCreated,
	}
	retired := &model.Agent{
		ID: "agt_retired", Name: "edge-retired", Status: model.AgentActive,
		CreatedAt: now.Add(-48 * time.Hour), LastSeenAt: &retiredSeen,
	}
	alreadyRevokedAt := now.Add(-90 * time.Minute)
	alreadyRevoked := &model.Agent{
		ID: "agt_revoked", Name: "edge-already-revoked", Status: model.AgentRevoked,
		CreatedAt: now.Add(-72 * time.Hour), LastSeenAt: &alreadyRevokedSeen, RevokedAt: &alreadyRevokedAt,
	}
	for _, agent := range []*model.Agent{online, reporter, never, retired, alreadyRevoked} {
		if err := f.store.CreateAgent(ctx, agent); err != nil {
			t.Fatalf("CreateAgent(%s): %v", agent.Name, err)
		}
	}
	if err := f.store.RecordReport(ctx, &model.AgentReport{
		AgentID:           reporter.ID,
		CertificateID:     f.cert.ID,
		Version:           f.cert.CurrentVersion,
		FingerprintSHA256: f.cert.FingerprintSHA256,
		InstalledAt:       reportSeen,
		LastSeenAt:        reportSeen,
		ReloadStatus:      "ok",
	}); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}

	metrics := telemetry.NewMetrics()
	summary, err := inventory.Refresh(ctx, f.store, metrics, now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("inventory.Refresh: %v", err)
	}
	if summary.Agents[string(model.AgentActive)] != 4 || summary.Agents[string(model.AgentRevoked)] != 1 {
		t.Fatalf("agent counts = %v, want active=4 revoked=1", summary.Agents)
	}
	if summary.AgentSeries != 4 {
		t.Fatalf("agent series = %d, want 4", summary.AgentSeries)
	}

	text := metrics.Render()
	if got := regressionMetric(t, text, `certwarden_agents_total{status="active"}`); got != 4 {
		t.Fatalf("active agent gauge = %v, want 4", got)
	}
	if got := regressionMetric(t, text, `certwarden_agents_total{status="revoked"}`); got != 1 {
		t.Fatalf("revoked agent gauge = %v, want 1", got)
	}
	for label, want := range map[string]time.Time{
		"edge-online":  onlineSeen,
		"edge-report":  reportSeen,
		"edge-never":   neverCreated,
		"edge-retired": retiredSeen,
	} {
		got := regressionMetric(t, text, `certwarden_agent_last_seen_seconds{agent="`+label+`"}`)
		if got != float64(want.Unix()) {
			t.Errorf("%s last seen = %.0f, want %d", label, got, want.Unix())
		}
	}
	if strings.Contains(text, `agent="edge-already-revoked"`) {
		t.Fatalf("pre-revoked agent leaked into last-seen series:\n%s", text)
	}

	// Revoking a previously active agent must move the status gauge and drop
	// its last-seen label on the next refresh, not leave a permanent alert.
	if err := f.store.RevokeAgent(ctx, retired.ID, now); err != nil {
		t.Fatalf("RevokeAgent: %v", err)
	}
	summary, err = inventory.Refresh(ctx, f.store, metrics, now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("inventory.Refresh after revoke: %v", err)
	}
	if summary.Agents[string(model.AgentActive)] != 3 || summary.Agents[string(model.AgentRevoked)] != 2 {
		t.Fatalf("agent counts after revoke = %v, want active=3 revoked=2", summary.Agents)
	}
	text = metrics.Render()
	if got := regressionMetric(t, text, `certwarden_agents_total{status="active"}`); got != 3 {
		t.Fatalf("active agent gauge after revoke = %v, want 3", got)
	}
	if got := regressionMetric(t, text, `certwarden_agents_total{status="revoked"}`); got != 2 {
		t.Fatalf("revoked agent gauge after revoke = %v, want 2", got)
	}
	if strings.Contains(text, `agent="edge-retired"`) {
		t.Fatalf("revoked agent left a stale last-seen series:\n%s", text)
	}
	if !strings.Contains(text, `agent="edge-report"`) {
		t.Fatalf("refresh dropped a live agent series:\n%s", text)
	}
}
