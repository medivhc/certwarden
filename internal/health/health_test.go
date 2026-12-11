package health

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCheckerAggregatesCriticalChecks(t *testing.T) {
	ok := NewChecker(
		Check{Name: "database", Critical: true, Check: func(context.Context) error { return nil }},
		Check{Name: "dns", Critical: false, Check: func(context.Context) error { return errors.New("provider missing") }},
	)
	ready, resp := ok.Ready(context.Background())
	if !ready || resp.Status != StatusReady {
		t.Fatalf("ready = %v status = %s, want ready", ready, resp.Status)
	}
	if len(resp.Checks) != 2 {
		t.Fatalf("checks = %+v", resp.Checks)
	}
	if resp.Checks[1].Status != "error" || resp.Checks[1].Error != "provider missing" {
		t.Fatalf("non-critical check = %+v", resp.Checks[1])
	}

	bad := NewChecker(
		Check{Name: "database", Critical: true, Check: func(context.Context) error { return errors.New("down") }},
	)
	ready, resp = bad.Ready(context.Background())
	if ready || resp.Status != StatusNotReady {
		t.Fatalf("ready = %v status = %s, want not_ready", ready, resp.Status)
	}
}

func TestCheckerRecoversFromPanicsAndTimeouts(t *testing.T) {
	c := NewChecker(
		Check{Name: "panic", Critical: true, Check: func(context.Context) error { panic("boom") }},
	)
	c.SetTimeout(10 * time.Millisecond)
	_, resp := c.Ready(context.Background())
	if resp.Checks[0].Status != "error" {
		t.Fatalf("panic check = %+v", resp.Checks[0])
	}

	slow := NewChecker(
		Check{Name: "slow", Critical: true, Check: func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
				return nil
			}
		}},
	)
	slow.SetTimeout(10 * time.Millisecond)
	_, resp = slow.Ready(context.Background())
	if resp.Status != StatusNotReady || resp.Checks[0].Error != "check timed out" {
		t.Fatalf("timeout response = %+v", resp)
	}
}

func TestCheckerServeHTTPStatusCodes(t *testing.T) {
	rec := httptest.NewRecorder()
	NewChecker().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("empty checker status = %d, want 200", rec.Code)
	}
	var body Response
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Status != StatusReady {
		t.Fatalf("body = %+v", body)
	}

	rec = httptest.NewRecorder()
	NewChecker(Check{Name: "db", Critical: true, Check: func(context.Context) error {
		return errors.New("down")
	}}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("failed checker status = %d, want 503", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func TestHTTPReachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/down" {
			http.Error(w, "nope", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := HTTPReachable("ca", srv.URL+"/directory", nil).Check(context.Background()); err != nil {
		t.Fatalf("healthy CA check: %v", err)
	}
	if err := HTTPReachable("ca", srv.URL+"/down", nil).Check(context.Background()); err == nil {
		t.Fatal("expected 5xx CA check to fail")
	}
	if err := HTTPReachable("ca", "", nil).Check(context.Background()); err == nil {
		t.Fatal("expected empty URL to fail")
	}
}
