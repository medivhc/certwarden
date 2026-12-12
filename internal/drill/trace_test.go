package drill

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"medivhc/tracekit"

	"github.com/medivhc/certwarden/internal/tracing"
)

func TestRunEmitsDrillResultTrace(t *testing.T) {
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

	report, err := Run(context.Background(), Options{
		WorkDir:  filepath.Join(t.TempDir(), "drill"),
		Domain:   "trace.drill.internal",
		Renewals: 1,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !report.OK {
		t.Fatalf("report not ok: %+v", report.Errors)
	}

	// A failed drill must also leave evidence, at error level.
	traceResult(&Report{
		Domain:     "trace.drill.internal",
		Renewals:   2,
		Errors:     []string{"renew: simulated failure"},
		DurationMS: 12,
	})
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	events, err := tracekit.Query(tracekit.QueryFilter{Dir: dir, Event: TraceEventDrillResult})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("drill.result events = %d, want 2", len(events))
	}
	okEvent, failedEvent := events[0], events[1]
	if okEvent.Level != tracekit.LevelInfo || fmt.Sprint(okEvent.KV["ok"]) != "true" {
		t.Fatalf("success event = %+v kv=%#v", okEvent, okEvent.KV)
	}
	if got := fmt.Sprint(okEvent.KV["renewals"]); got != "1" {
		t.Fatalf("renewals = %q, want 1", got)
	}
	if got := fmt.Sprint(okEvent.KV["certificate_id"]); got == "" {
		t.Fatal("success event has no certificate_id")
	}
	if got := fmt.Sprint(okEvent.KV["simulated_at"]); got == "" || got == "<nil>" {
		t.Fatalf("success event has no simulated_at: %#v", okEvent.KV)
	}
	if failedEvent.Level != tracekit.LevelError || fmt.Sprint(failedEvent.KV["ok"]) != "false" {
		t.Fatalf("failure event = %+v kv=%#v", failedEvent, failedEvent.KV)
	}
	if got := fmt.Sprint(failedEvent.KV["duration_ms"]); got != "12" {
		t.Fatalf("duration_ms = %q, want 12", got)
	}
}
