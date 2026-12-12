package renewal

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"medivhc/tracekit"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/tracing"
)

func TestExpiryTickTracesWithoutNotifier(t *testing.T) {
	rt, dir := initTrace(t)
	f := newFixture(t, time.Now().UTC().Add(5*24*time.Hour))
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{AlertRules: alerts.DefaultRules()})
	ctx := context.Background()

	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("ExpiryTick: %v", err)
	}
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("repeat ExpiryTick: %v", err)
	}
	events := queryEvents(t, rt, dir, alerts.TraceEventExpiry)
	if len(events) != 1 {
		t.Fatalf("expiry trace events = %d, want 1", len(events))
	}
	event := events[0]
	if event.Level != tracekit.LevelError {
		t.Fatalf("level = %v, want error for critical tier", event.Level)
	}
	if got := fmt.Sprint(event.KV["certificate_id"]); got != f.cert.ID {
		t.Fatalf("certificate_id = %q, want %q", got, f.cert.ID)
	}
	if got := fmt.Sprint(event.KV["rule"]); got != "expiring-7d" {
		t.Fatalf("rule = %q, want expiring-7d", got)
	}
	if got := fmt.Sprint(event.KV["days_left"]); got != "5" {
		t.Fatalf("days_left = %q, want 5", got)
	}
}

func TestRenewalFailureTraceHonoursAlertMinInterval(t *testing.T) {
	rt, dir := initTrace(t)
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{AlertMinInterval: time.Hour})
	ctx := context.Background()

	trace := func(id string, at time.Time) {
		r := &model.Renewal{
			ID:            id,
			CertificateID: f.cert.ID,
			Trigger:       model.RenewalTriggerScheduler,
		}
		s.notifyFailure(ctx, r, f.cert, errors.New("CA unavailable"), at)
	}

	trace("ren_first", f.now)
	trace("ren_inside_window", f.now.Add(59*time.Minute))
	if events := queryEvents(t, rt, dir, alerts.TraceEventRenewalFailed); len(events) != 1 {
		t.Fatalf("renewal trace events inside MinInterval = %d, want 1", len(events))
	}

	// The boundary itself is allowed, mirroring Webhook.Notify.
	trace("ren_boundary", f.now.Add(time.Hour))
	events := queryEvents(t, rt, dir, alerts.TraceEventRenewalFailed)
	if len(events) != 2 {
		t.Fatalf("renewal trace events after boundary = %d, want 2", len(events))
	}
	if got := fmt.Sprint(events[1].KV["renewal_id"]); got != "ren_boundary" {
		t.Fatalf("boundary renewal_id = %q", got)
	}
}

func TestNotifyFailureTracesWithoutNotifier(t *testing.T) {
	rt, dir := initTrace(t)
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	s := newTestScheduler(t, f, &fakeIssuer{}, Options{})
	r := &model.Renewal{
		ID:            "ren_trace",
		CertificateID: f.cert.ID,
		Trigger:       model.RenewalTriggerScheduler,
	}
	s.notifyFailure(context.Background(), r, f.cert, errors.New("CA unavailable"), f.now)

	events := queryEvents(t, rt, dir, alerts.TraceEventRenewalFailed)
	if len(events) != 1 {
		t.Fatalf("renewal trace events = %d, want 1", len(events))
	}
	event := events[0]
	if event.Level != tracekit.LevelError {
		t.Fatalf("level = %v, want error", event.Level)
	}
	if got := fmt.Sprint(event.KV["renewal_id"]); got != "ren_trace" {
		t.Fatalf("renewal_id = %q", got)
	}
	if got := fmt.Sprint(event.KV["trigger"]); got != "scheduler" {
		t.Fatalf("trigger = %q", got)
	}
	if got := fmt.Sprint(event.KV["error"]); got != "CA unavailable" {
		t.Fatalf("error = %q", got)
	}
}

func initTrace(t *testing.T) (*tracing.Runtime, string) {
	t.Helper()
	dir := t.TempDir()
	rt, err := tracing.Init(tracing.Config{
		Dir:           dir,
		Capacity:      1024,
		FlushInterval: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("tracing.Init: %v", err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return rt, dir
}

func queryEvents(t *testing.T, rt *tracing.Runtime, dir, event string) []tracekit.Event {
	t.Helper()
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	events, err := tracekit.Query(tracekit.QueryFilter{Dir: dir, Event: event})
	if err != nil {
		t.Fatalf("Query(%q): %v", event, err)
	}
	return events
}
