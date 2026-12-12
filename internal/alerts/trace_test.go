package alerts

import (
	"context"
	"fmt"
	"testing"
	"time"

	"medivhc/tracekit"

	"github.com/medivhc/certwarden/internal/tracing"
)

func TestTraceRecordsExpiryAndRenewalEvents(t *testing.T) {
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

	ctx, _ := tracing.Start(context.Background(), "alert.test")
	defer tracing.End(ctx)

	notAfter := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	daysLeft := 14
	Trace(ctx, Event{
		Type:          EventExpiryWarning,
		Severity:      SeverityWarning,
		Title:         "certificate expiring in 14 days: example.com",
		CertificateID: "cert_expiry",
		PrimaryDomain: "example.com",
		Rule:          "expiring-14d",
		NotAfter:      &notAfter,
		DaysLeft:      &daysLeft,
	})
	Trace(ctx, Event{
		Type:          EventRenewalFailed,
		Severity:      "critical",
		CertificateID: "cert_failed",
		PrimaryDomain: "api.example.com",
		RenewalID:     "ren_123",
		Trigger:       "scheduler",
		Error:         "acme: directory unreachable",
		DaysLeft:      &daysLeft,
		NotAfter:      &notAfter,
	})
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	expiry := queryTraceEvents(t, dir, TraceEventExpiry)
	if len(expiry) != 1 {
		t.Fatalf("expiry events = %d, want 1", len(expiry))
	}
	event := expiry[0]
	if event.Level != tracekit.LevelWarn {
		t.Fatalf("expiry level = %v, want warn", event.Level)
	}
	if got := fmt.Sprint(event.KV["certificate_id"]); got != "cert_expiry" {
		t.Fatalf("certificate_id = %q", got)
	}
	if got := fmt.Sprint(event.KV["rule"]); got != "expiring-14d" {
		t.Fatalf("rule = %q", got)
	}
	if got := fmt.Sprint(event.KV["days_left"]); got != "14" {
		t.Fatalf("days_left = %q", got)
	}
	if got := fmt.Sprint(event.KV["not_after"]); got != "2026-12-26T00:00:00Z" {
		t.Fatalf("not_after = %q", got)
	}

	failed := queryTraceEvents(t, dir, TraceEventRenewalFailed)
	if len(failed) != 1 {
		t.Fatalf("renewal events = %d, want 1", len(failed))
	}
	event = failed[0]
	if event.Level != tracekit.LevelError {
		t.Fatalf("renewal level = %v, want error", event.Level)
	}
	if got := fmt.Sprint(event.KV["renewal_id"]); got != "ren_123" {
		t.Fatalf("renewal_id = %q", got)
	}
	if got := fmt.Sprint(event.KV["trigger"]); got != "scheduler" {
		t.Fatalf("trigger = %q", got)
	}
	if got := fmt.Sprint(event.KV["error"]); got != "acme: directory unreachable" {
		t.Fatalf("error = %q", got)
	}
	if event.TraceID == 0 {
		t.Fatal("trace event has no trace id")
	}
}

func TestTraceEventNameCoversKnownAndCustomTypes(t *testing.T) {
	cases := map[string]string{
		EventExpiryWarning:  TraceEventExpiry,
		EventRenewalFailed:  TraceEventRenewalFailed,
		"renewal.recovered": "alert.renewal.recovered",
		"":                  "alert.event",
	}
	for input, want := range cases {
		if got := TraceEventName(input); got != want {
			t.Errorf("TraceEventName(%q) = %q, want %q", input, got, want)
		}
	}
}

func queryTraceEvents(t *testing.T, dir, event string) []tracekit.Event {
	t.Helper()
	events, err := tracekit.Query(tracekit.QueryFilter{Dir: dir, Event: event})
	if err != nil {
		t.Fatalf("Query(%q): %v", event, err)
	}
	return events
}
