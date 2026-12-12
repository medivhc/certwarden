package tracing_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"medivhc/tracekit"

	"github.com/medivhc/certwarden/internal/tracing"
)

func newRuntime(t *testing.T) (*tracing.Runtime, string) {
	t.Helper()
	dir := t.TempDir()
	rt, err := tracing.Init(tracing.Config{
		Dir:           dir,
		Capacity:      1024,
		FlushInterval: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return rt, dir
}

func queryEvents(t *testing.T, dir, event string) []tracekit.Event {
	t.Helper()
	events, err := tracekit.Query(tracekit.QueryFilter{Dir: dir, Event: event})
	if err != nil {
		t.Fatalf("Query(%q): %v", event, err)
	}
	return events
}

func TestSpanEventsCarryTraceIDToNDJSON(t *testing.T) {
	rt, dir := newRuntime(t)
	ctx, span := tracing.Start(context.Background(), "unit.work")
	if span.TraceID == 0 {
		t.Fatal("span has zero trace id")
	}
	if got := tracing.TraceID(ctx); got == "" {
		t.Fatal("TraceID returned empty")
	}
	tracing.Emit(ctx, tracing.LevelInfo, "unit.step",
		tracing.Str("key", "value"),
		tracing.Int("n", 7),
	)
	tracing.End(ctx)
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	var step *tracekit.Event
	for _, event := range queryEvents(t, dir, "unit.*") {
		if event.Name == "unit.step" {
			e := event
			step = &e
		}
	}
	if step == nil {
		t.Fatal("unit.step event not persisted")
	}
	if step.TraceID != span.TraceID || step.TraceID == 0 {
		t.Fatalf("trace id = %#x, want %#x", step.TraceID, span.TraceID)
	}
	if step.KV["key"] != "value" || fmt.Sprint(step.KV["n"]) != "7" {
		t.Fatalf("kv = %#v", step.KV)
	}
}

func TestEmitErrorAddsErrorField(t *testing.T) {
	rt, dir := newRuntime(t)
	ctx, _ := tracing.Start(context.Background(), "unit.error")
	tracing.EmitError(ctx, "unit.error.event", errors.New("boom"), tracing.Str("op", "save"))
	tracing.End(ctx)
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	events := queryEvents(t, dir, "unit.error.event")
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	event := events[0]
	if event.Level != tracekit.LevelError {
		t.Fatalf("level = %v, want error", event.Level)
	}
	if event.KV["error"] != "boom" || event.KV["op"] != "save" {
		t.Fatalf("kv = %#v", event.KV)
	}
	if event.TraceID == 0 {
		t.Fatal("error event has no trace id")
	}
}

func TestMiddlewareRecordsRequestLifecycle(t *testing.T) {
	rt, dir := newRuntime(t)
	handler := tracing.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("hello"))
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/agent/certificates?domain=example.com", nil))

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if rec.Header().Get("X-Trace-ID") == "" {
		t.Fatal("response has no X-Trace-ID header")
	}
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	var start, end *tracekit.Event
	for _, event := range queryEvents(t, dir, "http.request.*") {
		switch event.Name {
		case "http.request.start":
			e := event
			start = &e
		case "http.request.end":
			e := event
			end = &e
		}
	}
	if start == nil || end == nil {
		t.Fatalf("missing lifecycle events: start=%v end=%v", start, end)
	}
	if start.TraceID == 0 || end.TraceID != start.TraceID {
		t.Fatalf("trace ids start=%#x end=%#x", start.TraceID, end.TraceID)
	}
	if start.KV["method"] != "GET" || start.KV["path"] != "/v1/agent/certificates" {
		t.Fatalf("start kv = %#v", start.KV)
	}
	if fmt.Sprint(end.KV["status"]) != "201" || fmt.Sprint(end.KV["bytes"]) != "5" {
		t.Fatalf("end kv = %#v", end.KV)
	}
	if _, ok := end.KV["dur"]; !ok {
		t.Fatalf("end has no duration: %#v", end.KV)
	}
}

func TestMiddlewareRecordsPanic(t *testing.T) {
	rt, dir := newRuntime(t)
	handler := tracing.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("kaboom")
	}))
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("handler did not panic")
			}
		}()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/admin/orders", nil))
	}()
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	events := queryEvents(t, dir, "http.request.panic")
	if len(events) != 1 {
		t.Fatalf("panic events = %d, want 1", len(events))
	}
	if events[0].Level != tracekit.LevelError || events[0].KV["panic"] != "kaboom" {
		t.Fatalf("panic event = %+v kv=%#v", events[0], events[0].KV)
	}
}

func TestDefaultDirUsesEnv(t *testing.T) {
	tracePath := filepath.Join(t.TempDir(), "trace.ndjson")
	t.Setenv("CERTWARDEN_TRACE_PATH", tracePath)
	t.Setenv("CERTWARDEN_TRACE_DIR", "")
	if got := tracing.DefaultDir(); got != filepath.Dir(tracePath) {
		t.Fatalf("DefaultDir(PATH) = %q, want %q", got, filepath.Dir(tracePath))
	}
	t.Setenv("CERTWARDEN_TRACE_PATH", "")
	t.Setenv("CERTWARDEN_TRACE_DIR", "/tmp/certwarden-traces")
	if got := tracing.DefaultDir(); got != "/tmp/certwarden-traces" {
		t.Fatalf("DefaultDir = %q", got)
	}
	t.Setenv("CERTWARDEN_TRACE_DIR", "")
	if got := tracing.DefaultDir(); got != "./out" {
		t.Fatalf("DefaultDir = %q, want ./out", got)
	}
}

func TestInitFromEnvDisabledIsNoop(t *testing.T) {
	t.Setenv("CERTWARDEN_TRACE", "off")
	rt, err := tracing.InitFromEnv()
	if err != nil {
		t.Fatalf("InitFromEnv: %v", err)
	}
	rt.Emit(tracing.LevelInfo, "unit.disabled")
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
