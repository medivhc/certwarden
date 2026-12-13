package renewal

import (
	"context"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

// TestExpiryTickReconcilesLifecycleTiers wires the real SQLite-backed
// lifecycle into the scheduler and verifies that crossing into a more urgent
// tier resolves the previous alert record instead of leaving it firing.
func TestExpiryTickReconcilesLifecycleTiers(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(20*24*time.Hour))
	notifier := &fakeAlerts{}
	lifecycle, err := alerts.NewLifecycle(f.store, notifier, alerts.LifecycleConfig{
		Now: func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatalf("NewLifecycle: %v", err)
	}
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{
		Alerts:     lifecycle,
		AlertRules: alerts.DefaultRules(),
	})
	ctx := context.Background()

	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("first ExpiryTick: %v", err)
	}
	if got := len(notifier.snapshot()); got != 1 {
		t.Fatalf("first alerts = %d, want 1", got)
	}
	oldKey := alerts.AlertKey(alerts.Event{
		Type:          alerts.EventExpiryWarning,
		CertificateID: f.cert.ID,
		Rule:          "expiring-30d",
	})
	old, err := f.store.GetAlert(ctx, oldKey)
	if err != nil {
		t.Fatalf("GetAlert 30d: %v", err)
	}
	if old.Status != alerts.StatusFiring {
		t.Fatalf("30d alert status = %q", old.Status)
	}

	f.now = f.now.Add(7 * 24 * time.Hour)
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("escalation ExpiryTick: %v", err)
	}
	if got := len(notifier.snapshot()); got != 2 {
		t.Fatalf("alerts after escalation = %d, want 2", got)
	}
	old, err = f.store.GetAlert(ctx, oldKey)
	if err != nil {
		t.Fatalf("GetAlert 30d after escalation: %v", err)
	}
	if old.Status != alerts.StatusResolved || old.ResolveReason == "" {
		t.Fatalf("30d alert after escalation = %+v", old)
	}
	newKey := alerts.AlertKey(alerts.Event{
		Type:          alerts.EventExpiryWarning,
		CertificateID: f.cert.ID,
		Rule:          "expiring-14d",
	})
	escalated, err := f.store.GetAlert(ctx, newKey)
	if err != nil {
		t.Fatalf("GetAlert 14d: %v", err)
	}
	if escalated.Status != alerts.StatusFiring || escalated.Severity != alerts.SeverityWarning {
		t.Fatalf("14d alert = %+v", escalated)
	}
}
