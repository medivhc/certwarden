package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"medivhc/tracekit"

	"github.com/medivhc/certwarden/internal/tracing"
)

func TestAgentRoutesEmitRequestTrace(t *testing.T) {
	traceDir := t.TempDir()
	rt, err := tracing.Init(tracing.Config{Dir: traceDir, FlushInterval: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("tracing.Init: %v", err)
	}
	defer rt.Close()

	rec := httptest.NewRecorder()
	NewAgentAPI(nil, nil, nil, nil).Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Trace-ID") == "" {
		t.Fatal("missing X-Trace-ID response header")
	}
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	events, err := tracekit.Query(tracekit.QueryFilter{Dir: traceDir, Event: "http.request.*"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	var start, end bool
	for _, event := range events {
		if event.TraceID == 0 {
			t.Fatalf("event %s has no trace id", event.Name)
		}
		switch event.Name {
		case "http.request.start":
			start = true
		case "http.request.end":
			end = true
			if event.KV["path"] != "/healthz" {
				t.Fatalf("path = %#v", event.KV["path"])
			}
		}
	}
	if !start || !end {
		t.Fatalf("missing request lifecycle events: %+v", events)
	}
}
