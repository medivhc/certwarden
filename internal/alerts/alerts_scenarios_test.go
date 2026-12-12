package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestNotifyDoesNotBlockOnStalledReceiver locks the central operational
// promise of the alerting path: a hung webhook must never stall renewal.
func TestNotifyDoesNotBlockOnStalledReceiver(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { close(started) })
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{URL: srv.URL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	begin := time.Now()
	if err := w.Notify(context.Background(), Event{Type: EventRenewalFailed, CertificateID: "cert_slow"}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if elapsed := time.Since(begin); elapsed > 500*time.Millisecond {
		t.Fatalf("Notify blocked for %s with a stalled receiver", elapsed)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("delivery worker never reached the receiver")
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestQueueFullDoesNotPoisonDedupeWindow verifies that a rejected event can be
// retried immediately: only successfully queued events start the cooldown.
func TestQueueFullDoesNotPoisonDedupeWindow(t *testing.T) {
	release := make(chan struct{})
	arrived := make(chan struct{}, 8)
	var delivered atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived <- struct{}{}
		<-release
		delivered.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{
		URL:         srv.URL,
		QueueSize:   1,
		MinInterval: time.Hour,
		Timeout:     5 * time.Second,
		MaxRetries:  0,
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}

	ctx := context.Background()
	if err := w.Notify(ctx, Event{Type: EventRenewalFailed, CertificateID: "cert_a"}); err != nil {
		t.Fatalf("Notify A: %v", err)
	}
	select {
	case <-arrived:
	case <-time.After(2 * time.Second):
		t.Fatal("worker never picked up the first event")
	}
	if err := w.Notify(ctx, Event{Type: EventRenewalFailed, CertificateID: "cert_b"}); err != nil {
		t.Fatalf("Notify B: %v", err)
	}
	queued := Event{Type: EventRenewalFailed, CertificateID: "cert_c"}
	if err := w.Notify(ctx, queued); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("Notify C = %v, want ErrQueueFull", err)
	}

	// Drain A and B, then retry C. Because the rejected C never entered the
	// dedupe map, MinInterval must not suppress it.
	close(release)
	waitFor(t, 5*time.Second, func() bool { return delivered.Load() == 2 })
	if err := w.Notify(ctx, queued); err != nil {
		t.Fatalf("retry C: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool { return delivered.Load() == 3 })
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Close(closeCtx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestMinIntervalBoundaries pins the cooldown semantics used to suppress alert
// storms without hiding a new failure after the window elapses.
func TestMinIntervalBoundaries(t *testing.T) {
	var (
		mu      sync.Mutex
		events  []Event
		now     = time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
		baseNow = now
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event Event
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Errorf("decode: %v", err)
		}
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{
		URL:         srv.URL,
		MinInterval: time.Hour,
		Timeout:     time.Second,
		MaxRetries:  0,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	ctx := context.Background()
	first := Event{Type: EventRenewalFailed, CertificateID: "cert_1"}
	if err := w.Notify(ctx, first); err != nil {
		t.Fatalf("first: %v", err)
	}

	now = baseNow.Add(59*time.Minute + 59*time.Second)
	if err := w.Notify(ctx, first); err != nil {
		t.Fatalf("inside window: %v", err)
	}

	now = baseNow.Add(time.Hour)
	if err := w.Notify(ctx, first); err != nil {
		t.Fatalf("at boundary: %v", err)
	}

	now = baseNow.Add(time.Hour)
	if err := w.Notify(ctx, Event{Type: "renewal.recovered", CertificateID: "cert_1"}); err != nil {
		t.Fatalf("other type: %v", err)
	}
	if err := w.Notify(ctx, Event{Type: EventRenewalFailed, CertificateID: "cert_2"}); err != nil {
		t.Fatalf("other cert: %v", err)
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Close(closeCtx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 4 {
		t.Fatalf("delivered %d events, want 4 (one suppressed): %+v", len(events), events)
	}
}

// TestConcurrentNotifyDeliversDuplicateOnce exercises the dedupe lock under
// concurrent callers (run with -race).
func TestConcurrentNotifyDeliversDuplicateOnce(t *testing.T) {
	var delivered atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		delivered.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{
		URL:         srv.URL,
		QueueSize:   256,
		MinInterval: time.Hour,
		Timeout:     time.Second,
		MaxRetries:  0,
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.Notify(context.Background(), Event{Type: EventRenewalFailed, CertificateID: "cert_race"}); err != nil {
				t.Errorf("Notify: %v", err)
			}
		}()
	}
	wg.Wait()
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Close(closeCtx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := delivered.Load(); got != 1 {
		t.Fatalf("deliveries = %d, want exactly 1 for a duplicate storm", got)
	}
}

// TestCloseDrainsQueuedEvents proves shutdown does not drop accepted alerts.
func TestCloseDrainsQueuedEvents(t *testing.T) {
	var delivered atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		delivered.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{URL: srv.URL, QueueSize: 16, Timeout: time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	for i := 0; i < 8; i++ {
		if err := w.Notify(context.Background(), Event{Type: EventRenewalFailed, CertificateID: "cert_drain"}); err != nil {
			t.Fatalf("Notify %d: %v", i, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := delivered.Load(); got != 8 {
		t.Fatalf("deliveries after Close = %d, want 8", got)
	}
}

// TestCloseHonoursContextAndCanBeRetried verifies bounded shutdown when the
// receiver hangs, and that a later Close still drains the worker.
func TestCloseHonoursContextAndCanBeRetried(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		started <- struct{}{}
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{URL: srv.URL, Timeout: 30 * time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	if err := w.Notify(context.Background(), Event{Type: EventRenewalFailed}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("receiver was not called")
	}
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	err = w.Close(short)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close with short deadline = %v, want DeadlineExceeded", err)
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestRetryBackoffScheduleAndDefaults(t *testing.T) {
	w, err := NewWebhook(Config{
		URL:        "https://example.invalid/hook",
		RetryDelay: 2 * time.Second,
		MaxRetries: 10,
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()
	want := map[int]time.Duration{
		1: 2 * time.Second,
		2: 4 * time.Second,
		3: 8 * time.Second,
		4: 16 * time.Second,
		5: 30 * time.Second, // 32s is capped
		6: 30 * time.Second,
		9: 30 * time.Second,
	}
	for attempt, expected := range want {
		if got := w.backoff(attempt); got != expected {
			t.Errorf("backoff(%d) = %s, want %s", attempt, got, expected)
		}
	}

	defaults, err := NewWebhook(Config{URL: "https://example.invalid/hook"})
	if err != nil {
		t.Fatalf("NewWebhook defaults: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = defaults.Close(ctx)
	}()
	if defaults.cfg.Timeout != 10*time.Second || defaults.cfg.MaxRetries != 0 ||
		defaults.cfg.RetryDelay != 2*time.Second || defaults.cfg.QueueSize != 128 {
		t.Fatalf("defaults = %+v", defaults.cfg)
	}
	if defaults.cfg.UserAgent == "" {
		t.Fatalf("defaults = %+v", defaults.cfg)
	}
}

func TestSendStopsRetryingOnContextCancel(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{
		URL:        srv.URL,
		Timeout:    time.Second,
		MaxRetries: 3,
		RetryDelay: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	err = w.Send(ctx, Event{Type: EventRenewalFailed, CertificateID: "cert_ctx"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Send = %v, want context.Canceled", err)
	}
	if got := attempts.Load(); got > 2 {
		t.Fatalf("attempts = %d, want <=2 before cancellation", got)
	}
}

// TestEventPayloadContract locks the webhook document field names and proves
// private material never enters the JSON payload.
func TestEventPayloadContract(t *testing.T) {
	rawEvents := make(chan []byte, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		rawEvents <- body
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w, err := NewWebhook(Config{URL: srv.URL, Timeout: time.Second, MaxRetries: 0})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = w.Close(ctx)
	}()

	notAfter := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	days := 5
	full := Event{
		Type:          EventRenewalFailed,
		Severity:      "critical",
		Title:         "renewal failed",
		Message:       "CA unavailable",
		SentAt:        time.Date(2026, 12, 12, 2, 0, 0, 0, time.UTC),
		CertificateID: "cert_contract",
		PrimaryDomain: "example.com",
		RenewalID:     "ren_1",
		Trigger:       "scheduler",
		Error:         "upstream 503",
		NotAfter:      &notAfter,
		DaysLeft:      &days,
	}
	if err := w.Send(context.Background(), full); err != nil {
		t.Fatalf("Send full: %v", err)
	}
	assertPayloadKeys(t, <-rawEvents, []string{
		"certificate_id", "days_left", "error", "message", "not_after", "primary_domain",
		"renewal_id", "schema", "sent_at", "severity", "title", "trigger", "type",
	})

	if err := w.Send(context.Background(), Event{Type: EventRenewalFailed}); err != nil {
		t.Fatalf("Send minimal: %v", err)
	}
	assertPayloadKeys(t, <-rawEvents, []string{"schema", "sent_at", "severity", "type"})
}

func assertPayloadKeys(t *testing.T, raw []byte, want []string) {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("decode payload %s: %v", raw, err)
	}
	got := make([]string, 0, len(fields))
	for key := range fields {
		got = append(got, key)
	}
	sort.Strings(got)
	expected := append([]string(nil), want...)
	sort.Strings(expected)
	if strings.Join(got, ",") != strings.Join(expected, ",") {
		t.Fatalf("payload keys = %v, want %v (%s)", got, expected, raw)
	}
	lower := strings.ToLower(string(raw))
	for _, forbidden := range []string{"private_key", "privkey", "sealed", "token", "password"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("payload leaked %q: %s", forbidden, raw)
		}
	}
}

func waitFor(t *testing.T, timeout time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}
