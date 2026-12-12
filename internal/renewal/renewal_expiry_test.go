package renewal

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

func TestExpiryTickSendsEachTierOnce(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(20*24*time.Hour))
	notifier := &fakeAlerts{}
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{
		Alerts:     notifier,
		AlertRules: alerts.DefaultRules(),
	})
	ctx := context.Background()

	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("first ExpiryTick: %v", err)
	}
	events := notifier.snapshot()
	if len(events) != 1 {
		t.Fatalf("first alerts = %d, want 1", len(events))
	}
	if events[0].Type != alerts.EventExpiryWarning || events[0].Rule != "expiring-30d" || events[0].Severity != alerts.SeverityInfo {
		t.Fatalf("first alert = %+v", events[0])
	}
	if events[0].DaysLeft == nil || *events[0].DaysLeft != 20 {
		t.Fatalf("first days_left = %v, want 20", events[0].DaysLeft)
	}

	// A second scan at the same tier must stay quiet.
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("second ExpiryTick: %v", err)
	}
	if got := len(notifier.snapshot()); got != 1 {
		t.Fatalf("alerts after repeat scan = %d, want 1", got)
	}

	// Crossing into the 14-day tier escalates.
	f.now = f.now.Add(7 * 24 * time.Hour)
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("escalation ExpiryTick: %v", err)
	}
	events = notifier.snapshot()
	if len(events) != 2 {
		t.Fatalf("alerts after 14d escalation = %d, want 2", len(events))
	}
	if events[1].Rule != "expiring-14d" || events[1].Severity != alerts.SeverityWarning {
		t.Fatalf("escalation alert = %+v", events[1])
	}

	// Crossing into the 7-day tier escalates again.
	f.now = f.now.Add(7 * 24 * time.Hour)
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("critical ExpiryTick: %v", err)
	}
	events = notifier.snapshot()
	if len(events) != 3 {
		t.Fatalf("alerts after 7d escalation = %d, want 3", len(events))
	}
	if events[2].Rule != "expiring-7d" || events[2].Severity != alerts.SeverityCritical {
		t.Fatalf("critical alert = %+v", events[2])
	}
}

func TestExpiryTickTracesFailedDeliveryAndRetriesSameTier(t *testing.T) {
	rt, dir := initTrace(t)
	f := newFixture(t, time.Now().UTC().Add(20*24*time.Hour))
	notifier := &fakeAlerts{err: errors.New("webhook queue full")}
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{
		Alerts:     notifier,
		AlertRules: alerts.DefaultRules(),
	})
	ctx := context.Background()

	// A failed delivery must still leave a trace event, but must not mark the
	// tier as accepted.
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("first ExpiryTick: %v", err)
	}
	if got := len(notifier.snapshot()); got != 1 {
		t.Fatalf("delivery attempts = %d, want 1", got)
	}
	if sent, ok := s.expirySent[f.cert.ID]; ok {
		t.Fatalf("expirySent after failed delivery = %q, want unset", sent)
	}
	if events := queryEvents(t, rt, dir, alerts.TraceEventExpiry); len(events) != 1 {
		t.Fatalf("expiry trace events after failed delivery = %d, want 1", len(events))
	}

	// The next tick retries delivery. Only success records the tier; the trace
	// stream records that second attempt as well.
	notifier.setErr(nil)
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("retry ExpiryTick: %v", err)
	}
	if got := len(notifier.snapshot()); got != 2 {
		t.Fatalf("delivery attempts after retry = %d, want 2", got)
	}
	if sent := s.expirySent[f.cert.ID]; sent != "expiring-30d" {
		t.Fatalf("expirySent after retry = %q, want expiring-30d", sent)
	}
	if events := queryEvents(t, rt, dir, alerts.TraceEventExpiry); len(events) != 2 {
		t.Fatalf("expiry trace events after retry = %d, want 2", len(events))
	}

	// The successful tier is now remembered and stays quiet.
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("steady-state ExpiryTick: %v", err)
	}
	if got := len(notifier.snapshot()); got != 2 {
		t.Fatalf("delivery attempts after steady state = %d, want 2", got)
	}
	if events := queryEvents(t, rt, dir, alerts.TraceEventExpiry); len(events) != 2 {
		t.Fatalf("expiry trace events after steady state = %d, want 2", len(events))
	}
}

func TestExpiryTickSkipsCertificatesOutsideWindow(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(40*24*time.Hour))
	notifier := &fakeAlerts{}
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{
		Alerts:     notifier,
		AlertRules: alerts.DefaultRules(),
	})
	if err := s.ExpiryTick(context.Background(), f.now); err != nil {
		t.Fatalf("ExpiryTick: %v", err)
	}
	if events := notifier.snapshot(); len(events) != 0 {
		t.Fatalf("alerts = %+v, want none", events)
	}
}

func TestExpiryTickForgetsStateWhenCertificateLeavesWindow(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(20*24*time.Hour))
	notifier := &fakeAlerts{}
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{
		Alerts:     notifier,
		AlertRules: alerts.DefaultRules(),
	})
	ctx := context.Background()
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("first ExpiryTick: %v", err)
	}
	if got := len(notifier.snapshot()); got != 1 {
		t.Fatalf("first alerts = %d, want 1", got)
	}
	// Moving the clock back pushes the certificate outside the widest window,
	// which must clear the in-memory sent state.
	if err := s.ExpiryTick(ctx, f.now.Add(-20*24*time.Hour)); err != nil {
		t.Fatalf("out-of-window ExpiryTick: %v", err)
	}
	if len(s.expirySent) != 0 {
		t.Fatalf("expirySent = %+v, want empty", s.expirySent)
	}
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("re-entry ExpiryTick: %v", err)
	}
	if got := len(notifier.snapshot()); got != 2 {
		t.Fatalf("alerts after re-entry = %d, want 2", got)
	}
}

func TestExpiryTickNoopWithoutNotifierOrRules(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(5*24*time.Hour))
	notifier := &fakeAlerts{}
	withoutRules := newTestScheduler(t, f, &fakeIssuer{}, Options{Alerts: notifier})
	if err := withoutRules.ExpiryTick(context.Background(), f.now); err != nil {
		t.Fatalf("ExpiryTick without rules: %v", err)
	}
	withRules := newTestScheduler(t, f, &fakeIssuer{}, Options{AlertRules: alerts.DefaultRules()})
	if err := withRules.ExpiryTick(context.Background(), f.now); err != nil {
		t.Fatalf("ExpiryTick without notifier: %v", err)
	}
	if events := notifier.snapshot(); len(events) != 0 {
		t.Fatalf("alerts = %+v, want none", events)
	}
}
