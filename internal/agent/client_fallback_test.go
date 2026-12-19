package agent

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/config"
)

func TestClientFallbackRetriesGETPerEndpoint(t *testing.T) {
	var primaryAttempts, fallbackAttempts int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&primaryAttempts, 1)
		http.Error(w, "try again", http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fallbackAttempts, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"certificates": []any{}})
	}))
	defer fallback.Close()

	client := NewClient(config.AgentConfig{ServerURL: primary.URL, FallbackURL: fallback.URL, HTTPTimeout: "2s"})
	client.SetRetryPolicy(1, time.Millisecond, time.Millisecond)
	var sleeps int32
	client.setSleepForTest(func(context.Context, time.Duration) error {
		atomic.AddInt32(&sleeps, 1)
		return nil
	})
	var out map[string]any
	if err := client.do(context.Background(), http.MethodGet, "/v1/agent/certificates", nil, &out, false, nil); err != nil {
		t.Fatalf("GET via fallback: %v", err)
	}
	if got := atomic.LoadInt32(&primaryAttempts); got != 2 {
		t.Fatalf("primary attempts = %d, want 2 (initial + 1 retry)", got)
	}
	if got := atomic.LoadInt32(&fallbackAttempts); got != 1 {
		t.Fatalf("fallback attempts = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&sleeps); got != 1 {
		t.Fatalf("backoff sleeps = %d, want 1 (primary retry only)", got)
	}
}

func TestClientPOSTDoesNotFailoverToFallback(t *testing.T) {
	var primaryAttempts, fallbackAttempts int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&primaryAttempts, 1)
		http.Error(w, "try again", http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fallbackAttempts, 1)
		http.Error(w, "must not be called", http.StatusInternalServerError)
	}))
	defer fallback.Close()

	client := NewClient(config.AgentConfig{ServerURL: primary.URL, FallbackURL: fallback.URL, HTTPTimeout: "2s"})
	client.SetRetryPolicy(2, time.Millisecond, time.Millisecond)
	client.setSleepForTest(func(context.Context, time.Duration) error {
		t.Fatal("POST must not sleep for a retry")
		return nil
	})
	err := client.do(context.Background(), http.MethodPost, "/v1/agent/reports", map[string]any{"x": 1}, nil, false, nil)
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("POST error = %v, want 503 HTTPError", err)
	}
	if got := atomic.LoadInt32(&primaryAttempts); got != 1 {
		t.Fatalf("primary POST attempts = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&fallbackAttempts); got != 0 {
		t.Fatalf("fallback POST attempts = %d, want 0", got)
	}
}

func TestFetchBundleSendsETagAndHandlesNotModified(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("If-None-Match"); got != `"etag-1"` {
			t.Errorf("If-None-Match = %q, want %q", got, `"etag-1"`)
		}
		w.WriteHeader(http.StatusNotModified)
	}))
	defer srv.Close()

	client := NewClient(config.AgentConfig{ServerURL: srv.URL, HTTPTimeout: "2s"})
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate signing key: %v", err)
	}
	client.SetSession("agent_1", "access-token", key, time.Now().Add(time.Hour))
	bundle, etag, err := client.FetchBundle(context.Background(), "cert_1", `"etag-1"`)
	if !errors.Is(err, ErrNotModified) {
		t.Fatalf("FetchBundle error = %v, want ErrNotModified", err)
	}
	if bundle != nil {
		t.Fatalf("bundle = %#v, want nil on 304", bundle)
	}
	if etag != `"etag-1"` {
		t.Fatalf("etag = %q, want %q", etag, `"etag-1"`)
	}
}

func TestRetryWaitBackoffBounds(t *testing.T) {
	client := NewClient(config.AgentConfig{})
	client.SetRetryPolicy(3, 500*time.Millisecond, 5*time.Second)
	var delays []time.Duration
	client.setSleepForTest(func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	})
	base := 500 * time.Millisecond
	for attempt := 0; attempt < 3; attempt++ {
		if err := client.retryWait(context.Background(), attempt); err != nil {
			t.Fatalf("retryWait(%d): %v", attempt, err)
		}
	}
	if len(delays) != 3 {
		t.Fatalf("recorded delays = %d, want 3", len(delays))
	}
	for i, delay := range delays {
		low := base << i
		high := low + low/4
		if low > 5*time.Second {
			low, high = 5*time.Second, 5*time.Second
		}
		if delay < low || delay > high {
			t.Errorf("delay[%d] = %s, want within [%s, %s]", i, delay, low, high)
		}
	}
}
