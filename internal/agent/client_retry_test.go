package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/config"
)

func TestClientRetriesGETOnTransientStatus(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&attempts, 1) < 3 {
			http.Error(w, "try again", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"certificates": []any{}})
	}))
	defer srv.Close()

	client := NewClient(config.AgentConfig{ServerURL: srv.URL, HTTPTimeout: "2s"})
	client.SetRetryPolicy(2, time.Millisecond, time.Millisecond)
	var sleeps int32
	client.setSleepForTest(func(context.Context, time.Duration) error {
		atomic.AddInt32(&sleeps, 1)
		return nil
	})
	var out map[string]any
	if err := client.do(context.Background(), http.MethodGet, "/v1/agent/certificates", nil, &out, false, nil); err != nil {
		t.Fatalf("GET: %v", err)
	}
	if got := atomic.LoadInt32(&attempts); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
	if got := atomic.LoadInt32(&sleeps); got != 2 {
		t.Fatalf("backoff sleeps = %d, want 2", got)
	}
}

func TestClientRetriesGETOnTransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	client := NewClient(config.AgentConfig{ServerURL: url, HTTPTimeout: "500ms"})
	client.SetRetryPolicy(1, time.Millisecond, time.Millisecond)
	var sleeps int32
	client.setSleepForTest(func(context.Context, time.Duration) error {
		atomic.AddInt32(&sleeps, 1)
		return nil
	})
	var out map[string]any
	if err := client.do(context.Background(), http.MethodGet, "/v1/agent/certificates", nil, &out, false, nil); err == nil {
		t.Fatal("GET against a closed server succeeded")
	}
	if got := atomic.LoadInt32(&sleeps); got != 1 {
		t.Fatalf("backoff sleeps = %d, want 1", got)
	}
}

func TestClientDoesNotRetryPOST(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		http.Error(w, "try again", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	client := NewClient(config.AgentConfig{ServerURL: srv.URL, HTTPTimeout: "2s"})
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
	if got := atomic.LoadInt32(&attempts); got != 1 {
		t.Fatalf("POST attempts = %d, want 1", got)
	}
}
