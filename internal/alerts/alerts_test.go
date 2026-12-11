package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWebhookDeliversJSONAndHeaders(t *testing.T) {
	var (
		mu      sync.Mutex
		events  []Event
		headers http.Header
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		if got := r.Header.Get("X-Test-Token"); got != "secret" {
			t.Errorf("X-Test-Token = %q", got)
		}
		var event Event
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Errorf("decode event: %v", err)
		}
		mu.Lock()
		events = append(events, event)
		headers = r.Header.Clone()
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{
		URL:        srv.URL,
		MaxRetries: 0,
		Timeout:    time.Second,
		Headers:    map[string]string{"X-Test-Token": "secret"},
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	event := Event{
		Type:          EventRenewalFailed,
		Severity:      "error",
		Title:         "renewal failed",
		CertificateID: "cert_0123456789abcdefghij",
		PrimaryDomain: "example.com",
		RenewalID:     "ren_1",
		Error:         "CA unavailable",
	}
	if err := w.Notify(context.Background(), event); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if err := w.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	got := events[0]
	if got.Schema != Schema || got.Type != EventRenewalFailed || got.CertificateID != event.CertificateID {
		t.Fatalf("event = %+v", got)
	}
	if got.SentAt.IsZero() {
		t.Fatal("sent_at was not populated")
	}
	if headers.Get("User-Agent") == "" {
		t.Fatal("User-Agent header is missing")
	}
}

func TestWebhookSuppressesDuplicateInsideMinInterval(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		count.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 12, 1, 2, 3, 0, time.UTC)
	w, err := NewWebhook(Config{
		URL:         srv.URL,
		MinInterval: time.Hour,
		MaxRetries:  0,
		Timeout:     time.Second,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	event := Event{Type: EventRenewalFailed, CertificateID: "cert_1"}
	if err := w.Notify(context.Background(), event); err != nil {
		t.Fatalf("first Notify: %v", err)
	}
	if err := w.Notify(context.Background(), event); err != nil {
		t.Fatalf("second Notify: %v", err)
	}
	if err := w.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := count.Load(); got != 1 {
		t.Fatalf("deliveries = %d, want 1 (duplicate suppressed)", got)
	}

	// A different certificate is not suppressed.
	w, err = NewWebhook(Config{
		URL:         srv.URL,
		MinInterval: time.Hour,
		MaxRetries:  0,
		Timeout:     time.Second,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	if err := w.Notify(context.Background(), Event{Type: EventRenewalFailed, CertificateID: "cert_2"}); err != nil {
		t.Fatalf("Notify other cert: %v", err)
	}
	if err := w.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := count.Load(); got != 2 {
		t.Fatalf("deliveries = %d, want 2", got)
	}
}

func TestWebhookRetriesTransientFailure(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "try later", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{
		URL:        srv.URL,
		MaxRetries: 1,
		RetryDelay: time.Millisecond,
		Timeout:    time.Second,
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	if err := w.Notify(context.Background(), Event{Type: EventRenewalFailed, CertificateID: "cert_1"}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if err := w.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("attempts = %d, want 2", got)
	}
}

func TestSendDeliversSynchronously(t *testing.T) {
	var got Event
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode event: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	webhook, err := NewWebhook(Config{URL: srv.URL, Timeout: time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	defer webhook.Close(context.Background())
	event := Event{Type: EventRenewalFailed, CertificateID: "cert_send", PrimaryDomain: "send.example"}
	if err := webhook.Send(context.Background(), event); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if got.Type != EventRenewalFailed || got.CertificateID != "cert_send" || got.SentAt.IsZero() {
		t.Fatalf("event = %+v", got)
	}
}

func TestSendReturnsFinalDeliveryError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusBadGateway)
	}))
	defer srv.Close()

	webhook, err := NewWebhook(Config{
		URL:        srv.URL,
		Timeout:    time.Second,
		MaxRetries: 1,
		RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	defer webhook.Close(context.Background())
	if err := webhook.Send(context.Background(), Event{Type: EventRenewalFailed}); err == nil {
		t.Fatal("Send returned nil for a failing receiver")
	}
}

func TestWebhookValidationAndLifecycle(t *testing.T) {
	if _, err := NewWebhook(Config{}); err == nil {
		t.Fatal("NewWebhook accepted an empty URL")
	}
	if _, err := NewWebhook(Config{URL: "not a url"}); err == nil {
		t.Fatal("NewWebhook accepted an invalid URL")
	}

	w, err := NewWebhook(Config{URL: "https://example.invalid/hook", MaxRetries: 0, Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	if err := w.Notify(context.Background(), Event{}); err == nil {
		t.Fatal("Notify accepted an empty event type")
	}
	if err := w.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := w.Notify(context.Background(), Event{Type: EventRenewalFailed}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Notify after Close = %v, want ErrClosed", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w2, err := NewWebhook(Config{URL: "https://example.invalid/hook", MaxRetries: 0})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	defer w2.Close(context.Background())
	if err := w2.Notify(ctx, Event{Type: EventRenewalFailed}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Notify with cancelled ctx = %v, want context.Canceled", err)
	}
}
