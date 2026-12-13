// Package alerts delivers operational notifications to a configurable HTTP
// webhook.
//
// Notify is intentionally non-blocking: events are queued to a background
// worker so a slow or unavailable webhook can never stall renewal, ACME, or
// HTTP request handling. A small per-event cooldown suppresses alert storms
// when a certificate keeps failing to renew.
package alerts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// Schema identifies the webhook payload contract.
	Schema = "certwarden.alert/v1"
	// EventRenewalFailed is emitted when a scheduled renewal exhausts an
	// attempt and is marked failed.
	EventRenewalFailed = "renewal.failed"
	// EventExpiryWarning is emitted when a certificate crosses an expiry rule
	// threshold configured in the alert rule ladder.
	EventExpiryWarning = "certificate.expiring"
	// EventExpiryRecovered is emitted when a certificate leaves the expiry
	// ladder, typically because it was renewed or replaced.
	EventExpiryRecovered = "certificate.recovered"
	// EventRenewalRecovered is emitted when a certificate renews successfully
	// after one or more failed attempts.
	EventRenewalRecovered = "renewal.recovered"
)

// Errors returned by the webhook notifier.
var (
	ErrQueueFull = errors.New("alerts: webhook queue is full")
	ErrClosed    = errors.New("alerts: webhook is closed")
)

// Event is the JSON document posted to the configured webhook.
//
// The payload deliberately contains only certificate metadata and a clipped
// error string. It never includes private keys, tokens, or DNS credentials.
type Event struct {
	Schema        string     `json:"schema"`
	Type          string     `json:"type"`
	Severity      string     `json:"severity"`
	Title         string     `json:"title,omitempty"`
	Message       string     `json:"message,omitempty"`
	SentAt        time.Time  `json:"sent_at"`
	CertificateID string     `json:"certificate_id,omitempty"`
	PrimaryDomain string     `json:"primary_domain,omitempty"`
	RenewalID     string     `json:"renewal_id,omitempty"`
	Trigger       string     `json:"trigger,omitempty"`
	Rule          string     `json:"rule,omitempty"`
	Error         string     `json:"error,omitempty"`
	NotAfter      *time.Time `json:"not_after,omitempty"`
	DaysLeft      *int       `json:"days_left,omitempty"`
}

// Notifier accepts one alert event. Implementations must be safe for
// concurrent use.
type Notifier interface {
	Notify(ctx context.Context, event Event) error
}

// RecoveryNotifier is implemented by Lifecycle. Schedulers use it to close
// alerts when a certificate or renewal recovers, and to drive repeat/prune
// work from their existing tick.
type RecoveryNotifier interface {
	Notifier
	ReconcileExpiry(ctx context.Context, active map[string]string) error
	ResolveRenewal(ctx context.Context, certificateID, reason string) error
	Tick(ctx context.Context) error
}

// Config controls webhook delivery.
type Config struct {
	// URL is the HTTP(S) endpoint that receives a JSON Event document.
	URL string
	// MinInterval suppresses repeated events with the same type and
	// certificate ID inside the window. Zero disables suppression.
	MinInterval time.Duration
	// Timeout bounds one HTTP attempt. Defaults to 10s.
	Timeout time.Duration
	// MaxRetries is the number of additional attempts after the first
	// failure. Defaults to 3.
	MaxRetries int
	// RetryDelay is the base exponential backoff between attempts. Defaults
	// to 2s and is capped at 30s.
	RetryDelay time.Duration
	// QueueSize bounds the in-memory event queue. Defaults to 128.
	QueueSize int
	// Headers adds static request headers (for example an ntfy topic token or
	// a Discord gateway API key).
	Headers map[string]string
	// Format selects the payload encoding: json (default), slack, discord,
	// teams, ntfy, or pagerduty.
	Format string
	// Events restricts this webhook to the listed event types. Empty delivers
	// every event.
	Events []string
	// UserAgent identifies certwarden to the receiver.
	UserAgent string
	// Client optionally replaces the default HTTP client.
	Client *http.Client
	// Logger receives delivery diagnostics. Nil uses slog.Default().
	Logger *slog.Logger
	// Now is injectable for deterministic tests.
	Now func() time.Time
}

// Webhook is a queue-backed Notifier.
type Webhook struct {
	cfg    Config
	client *http.Client
	logger *slog.Logger
	now    func() time.Time

	queue  chan Event
	events map[string]struct{}
	wg     sync.WaitGroup

	mu     sync.Mutex
	closed bool
	last   map[string]time.Time
}

// NewWebhook validates cfg and starts its background delivery worker. Call
// Close to drain queued events and stop the worker.
func NewWebhook(cfg Config) (*Webhook, error) {
	rawURL := strings.TrimSpace(cfg.URL)
	if rawURL == "" {
		return nil, errors.New("alerts: webhook URL is required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("alerts: invalid webhook URL %q", rawURL)
	}
	cfg.URL = rawURL
	if cfg.MinInterval < 0 {
		cfg.MinInterval = 0
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = 2 * time.Second
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 128
	}
	if strings.TrimSpace(cfg.UserAgent) == "" {
		cfg.UserAgent = "certwarden-alerts/1"
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	headers := make(map[string]string, len(cfg.Headers))
	for key, value := range cfg.Headers {
		if strings.TrimSpace(key) != "" {
			headers[key] = value
		}
	}
	cfg.Headers = headers

	format, err := NormalizeFormat(cfg.Format)
	if err != nil {
		return nil, err
	}
	cfg.Format = format
	events := make(map[string]struct{}, len(cfg.Events))
	for _, eventType := range cfg.Events {
		eventType = strings.TrimSpace(eventType)
		if eventType != "" {
			events[eventType] = struct{}{}
		}
	}

	w := &Webhook{
		cfg:    cfg,
		client: client,
		logger: logger,
		now:    now,
		queue:  make(chan Event, cfg.QueueSize),
		events: events,
		last:   make(map[string]time.Time),
	}
	w.wg.Add(1)
	go w.run()
	return w, nil
}

// Notify implements Notifier. It drops duplicate events inside MinInterval and
// returns ErrQueueFull instead of blocking when the queue is saturated.
func (w *Webhook) Notify(ctx context.Context, event Event) error {
	if w == nil {
		return errors.New("alerts: nil webhook")
	}
	if err := ctxError(ctx); err != nil {
		return err
	}
	now := w.now().UTC()
	event, err := prepareEvent(event, now)
	if err != nil {
		return err
	}
	if len(w.events) > 0 {
		if _, ok := w.events[event.Type]; !ok {
			return nil
		}
	}
	key := event.Type + "\x00" + event.CertificateID

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return ErrClosed
	}
	if w.cfg.MinInterval > 0 {
		if last, ok := w.last[key]; ok && now.Sub(last) < w.cfg.MinInterval {
			return nil
		}
	}
	select {
	case w.queue <- event:
		if w.cfg.MinInterval > 0 {
			w.last[key] = now
		}
		return nil
	default:
		return ErrQueueFull
	}
}

// Send delivers one event synchronously, including retries, and returns the
// final delivery error. It bypasses the queue and deduplication and is meant
// for operator diagnostics such as `warden-server alert-test`.
func (w *Webhook) Send(ctx context.Context, event Event) error {
	if w == nil {
		return errors.New("alerts: nil webhook")
	}
	if err := ctxError(ctx); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	prepared, err := prepareEvent(event, w.now().UTC())
	if err != nil {
		return err
	}
	return w.deliver(ctx, prepared)
}

func prepareEvent(event Event, now time.Time) (Event, error) {
	if strings.TrimSpace(event.Type) == "" {
		return Event{}, errors.New("alerts: event type is required")
	}
	if event.Schema == "" {
		event.Schema = Schema
	}
	if event.SentAt.IsZero() {
		event.SentAt = now
	}
	return event, nil
}

func ctxError(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

// Close stops accepting events, drains the queue, and waits for the worker.
// The supplied context bounds how long Close waits.
func (w *Webhook) Close(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Webhook) run() {
	defer w.wg.Done()
	for event := range w.queue {
		if err := w.deliver(context.Background(), event); err != nil {
			w.logger.Warn("alerts: webhook delivery failed",
				"event", event.Type,
				"cert_id", event.CertificateID,
				"error", err,
			)
		}
	}
}

func (w *Webhook) deliver(ctx context.Context, event Event) error {
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := FormatEvent(w.cfg.Format, event)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt <= w.cfg.MaxRetries; attempt++ {
		if attempt > 0 {
			if err := sleepContext(ctx, w.backoff(attempt)); err != nil {
				return err
			}
		}
		if err := w.post(ctx, payload); err != nil {
			lastErr = err
			continue
		}
		w.logger.Debug("alerts: webhook delivered",
			"event", event.Type,
			"cert_id", event.CertificateID,
			"attempt", attempt+1,
		)
		return nil
	}
	return fmt.Errorf("alerts: webhook delivery failed after %d attempts: %w", w.cfg.MaxRetries+1, lastErr)
}

func (w *Webhook) backoff(attempt int) time.Duration {
	delay := w.cfg.RetryDelay
	for i := 1; i < attempt; i++ {
		if delay >= 30*time.Second {
			break
		}
		delay *= 2
	}
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	return delay
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (w *Webhook) post(parent context.Context, payload Payload) error {
	ctx, cancel := context.WithTimeout(parent, w.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.URL, bytes.NewReader(payload.Body))
	if err != nil {
		return fmt.Errorf("alerts: build webhook request: %w", err)
	}
	contentType := payload.ContentType
	if contentType == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", w.cfg.UserAgent)
	for key, value := range payload.Headers {
		req.Header.Set(key, value)
	}
	for key, value := range w.cfg.Headers {
		req.Header.Set(key, value)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("alerts: post webhook: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("alerts: webhook returned %s", resp.Status)
	}
	return nil
}
