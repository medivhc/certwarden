// Package orders implements the ACME order worker and manual-DNS pause/resume
// flow.
package orders

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

const (
	defaultInterval = 15 * time.Second
	defaultTimeout  = 5 * time.Minute
	defaultKeyType  = protocol.KeyTypeECDSAP256
)

var (
	// ErrNoSaver is returned when an order succeeds but no certificate saver is
	// configured.
	ErrNoSaver = errors.New("orders: certificate saver is not configured")
	// ErrInvalidOrder is returned when an order cannot be persisted or advanced.
	ErrInvalidOrder = errors.New("orders: invalid order")
)

// CreateRequest is the input for a new order.
type CreateRequest struct {
	AccountID      string
	Names          []string
	ChallengeType  protocol.ChallengeType
	DNSProvider    string
	Trigger        model.OrderTrigger
	IdempotencyKey string
}

// CertificateSaver persists an issued certificate. It is implemented by
// *certrepo.Service.
type CertificateSaver interface {
	SaveIssued(ctx context.Context, result *acme.IssueResult, meta certrepo.IssueMeta) (*model.Certificate, error)
}

// Metrics is the subset of telemetry.Metrics used by the worker.
type Metrics interface {
	ObserveOrder(status, challenge string)
}

// Options configures the order worker. Zero values receive safe defaults.
type Options struct {
	AccountID     string
	KeyType       protocol.KeyType
	Challenge     protocol.ChallengeType
	DNSProvider   string
	CheckInterval time.Duration
	IssueTimeout  time.Duration
	MaxAttempts   int
	// RetryBackoff delays a retry based on the number of failed attempts.
	// The last entry is reused for later attempts.
	RetryBackoff []time.Duration
	Saver        CertificateSaver
	Metrics      Metrics
	Logger       *slog.Logger
	Now          func() time.Time
}

// Worker drives orders from queued to valid/invalid.
type Worker struct {
	store        store.Store
	issuer       acme.Issuer
	dns          *dns.Factory
	accountID    string
	keyType      protocol.KeyType
	challenge    protocol.ChallengeType
	dnsProvider  string
	interval     time.Duration
	timeout      time.Duration
	maxAttempts  int
	retryBackoff []time.Duration
	saver        CertificateSaver
	metrics      Metrics
	logger       *slog.Logger
	now          func() time.Time
	createMu     sync.Mutex
	creating     map[string]struct{}
}

// NewWorker constructs an order worker.
func NewWorker(s store.Store, issuer acme.Issuer, factory *dns.Factory) *Worker {
	return NewWorkerWithOptions(s, issuer, factory, Options{})
}

// NewWorkerWithOptions constructs a fully configured order worker.
func NewWorkerWithOptions(s store.Store, issuer acme.Issuer, factory *dns.Factory, opts Options) *Worker {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	keyType := opts.KeyType
	if keyType == "" {
		keyType = defaultKeyType
	}
	challenge := opts.Challenge
	if challenge == "" {
		challenge = protocol.ChallengeDNS01
	}
	interval := opts.CheckInterval
	if interval <= 0 {
		interval = defaultInterval
	}
	timeout := opts.IssueTimeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	maxAttempts := opts.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	backoff := opts.RetryBackoff
	if len(backoff) == 0 {
		backoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		store:        s,
		issuer:       issuer,
		dns:          factory,
		accountID:    opts.AccountID,
		keyType:      keyType,
		challenge:    challenge,
		dnsProvider:  opts.DNSProvider,
		interval:     interval,
		timeout:      timeout,
		maxAttempts:  maxAttempts,
		retryBackoff: backoff,
		saver:        opts.Saver,
		metrics:      opts.Metrics,
		logger:       logger,
		now:          now,
	}
}

// SetClock replaces the worker clock. It is primarily useful in tests.
func (w *Worker) SetClock(now func() time.Time) {
	if now != nil {
		w.now = now
	}
}

// SetSaver wires certificate persistence after construction.
func (w *Worker) SetSaver(saver CertificateSaver) { w.saver = saver }

// Create persists a new queued order.
func (w *Worker) Create(ctx context.Context, req CreateRequest) (*model.Order, error) {
	if w == nil || w.store == nil {
		return nil, errors.New("orders: store is not configured")
	}
	names, err := normalizeNames(req.Names)
	if err != nil {
		return nil, err
	}
	challenge := req.ChallengeType
	if challenge == "" {
		challenge = w.challenge
	}
	switch challenge {
	case protocol.ChallengeDNS01, protocol.ChallengeHTTP01:
	default:
		return nil, fmt.Errorf("%w: unsupported challenge %q", ErrInvalidOrder, challenge)
	}
	accountID := req.AccountID
	if accountID == "" {
		accountID = w.accountID
	}
	if accountID == "" {
		return nil, fmt.Errorf("%w: account id is required", ErrInvalidOrder)
	}
	trigger := req.Trigger
	if trigger == "" {
		trigger = model.OrderTriggerManual
	}
	provider := req.DNSProvider
	if provider == "" {
		provider = w.dnsProvider
	}
	if provider != w.dnsProvider {
		return nil, fmt.Errorf("%w: per-order DNS provider %q is not supported", ErrInvalidOrder, provider)
	}
	createKey := orderCreateKey(accountID, challenge, provider, names)
	if !w.beginCreate(createKey) {
		return nil, fmt.Errorf("%w: an identical order is already being created", store.ErrConflict)
	}
	defer w.endCreate(createKey)
	now := w.now().UTC()
	order := &model.Order{
		ID:             newOrderID(),
		AccountID:      accountID,
		Domains:        names,
		ChallengeType:  challenge,
		Status:         model.OrderQueued,
		IdempotencyKey: strings.TrimSpace(req.IdempotencyKey),
		Trigger:        trigger,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := w.store.CreateOrder(ctx, order); err != nil {
		if errors.Is(err, store.ErrConflict) && order.IdempotencyKey != "" {
			return nil, fmt.Errorf("%w: idempotency key %q already used", store.ErrConflict, order.IdempotencyKey)
		}
		return nil, fmt.Errorf("orders: create order: %w", err)
	}
	tracing.Emit(ctx, tracing.LevelInfo, "order.create",
		tracing.Str("order_id", order.ID),
		tracing.Str("challenge", string(challenge)),
		tracing.Int("names", int64(len(names))),
		tracing.Str("trigger", string(trigger)),
	)
	if w.metrics != nil {
		w.metrics.ObserveOrder(string(order.Status), string(order.ChallengeType))
	}
	return order, nil
}

// Run processes runnable orders until the context is canceled.
func (w *Worker) Run(ctx context.Context) error {
	if w == nil || w.store == nil {
		return errors.New("orders: store is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := w.runOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
		w.logger.Warn("orders: scan failed", "error", err)
	}
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := w.runOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
				w.logger.Warn("orders: scan failed", "error", err)
			}
		}
	}
}

func (w *Worker) runOnce(ctx context.Context) error {
	runnable, err := w.store.ListRunnableOrders(ctx, 100)
	if err != nil {
		return fmt.Errorf("orders: list runnable: %w", err)
	}
	var errs []error
	now := w.now().UTC()
	for _, order := range runnable {
		if order.Status == model.OrderQueued && order.Attempts > 0 && !w.retryReady(order, now) {
			continue
		}
		if err := w.Process(ctx, order.ID); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// retryReady applies the configured backoff between failed attempts. UpdatedAt
// is the last attempted timestamp, so no schema change is needed.
func (w *Worker) retryReady(order *model.Order, now time.Time) bool {
	if len(w.retryBackoff) == 0 {
		return true
	}
	index := order.Attempts - 1
	if index >= len(w.retryBackoff) {
		index = len(w.retryBackoff) - 1
	}
	delay := w.retryBackoff[index]
	if delay <= 0 {
		return true
	}
	return now.Sub(order.UpdatedAt) >= delay
}

// Process advances one order to its next state.
func (w *Worker) Process(ctx context.Context, orderID string) (err error) {
	if w == nil || w.store == nil {
		return errors.New("orders: store is not configured")
	}
	order, err := w.store.GetOrder(ctx, orderID)
	if err != nil {
		return fmt.Errorf("orders: load order %s: %w", orderID, err)
	}
	switch order.Status {
	case model.OrderValid, model.OrderInvalid, model.OrderExpired, model.OrderCanceled:
		return nil
	case model.OrderAwaitingDNS:
		// The automatic workers cannot complete a manual continuation. Leave
		// the order for ContinueManual instead of marking it invalid.
		return nil
	}
	ctx, _ = tracing.Start(ctx, "order.process")
	defer tracing.End(ctx)
	order.Status = model.OrderProcessing
	order.Attempts++
	order.UpdatedAt = w.now().UTC()
	if err := w.store.UpdateOrder(ctx, order); err != nil {
		return fmt.Errorf("orders: mark processing: %w", err)
	}
	tracing.Emit(ctx, tracing.LevelInfo, "order.process.start",
		tracing.Str("order_id", order.ID),
		tracing.Str("challenge", string(order.ChallengeType)),
		tracing.Int("names", int64(len(order.Domains))),
		tracing.Int("attempt", int64(order.Attempts)),
	)
	if w.issuer == nil {
		return w.fail(ctx, order, errors.New("issuer is not configured"))
	}
	if w.saver == nil {
		return w.fail(ctx, order, ErrNoSaver)
	}
	names := order.Domains
	keyType := w.keyType
	issueCtx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	result, err := w.issuer.Issue(issueCtx, acme.IssueRequest{
		AccountID:      order.AccountID,
		Names:          names,
		KeyType:        keyType,
		Challenge:      order.ChallengeType,
		DNSProvider:    w.dnsProvider,
		IdempotencyKey: order.ID,
	})
	if err != nil {
		return w.fail(ctx, order, fmt.Errorf("issue: %w", err))
	}
	saved, err := w.saver.SaveIssued(ctx, result, certrepo.IssueMeta{
		PrimaryDomain: names[0],
		Names:         names,
		KeyType:       keyType,
		OrderID:       order.ID,
	})
	if err != nil {
		return w.fail(ctx, order, fmt.Errorf("save certificate: %w", err))
	}
	order.Status = model.OrderValid
	order.ACMEOrderURL = result.ACMEOrderURL
	order.Error = ""
	order.UpdatedAt = w.now().UTC()
	if err := w.store.UpdateOrder(ctx, order); err != nil {
		return fmt.Errorf("orders: mark valid: %w", err)
	}
	if w.metrics != nil {
		w.metrics.ObserveOrder(string(order.Status), string(order.ChallengeType))
	}
	tracing.Emit(ctx, tracing.LevelInfo, "order.process.done",
		tracing.Str("order_id", order.ID),
		tracing.Str("cert_id", saved.ID),
		tracing.Int("version", int64(saved.CurrentVersion)),
		tracing.Str("fingerprint_sha256", saved.FingerprintSHA256),
	)
	return nil
}

// ContinueManual resumes an order paused in awaiting_dns.
func (w *Worker) ContinueManual(ctx context.Context, orderID string) error {
	if w == nil || w.store == nil {
		return errors.New("orders: store is not configured")
	}
	order, err := w.store.GetOrder(ctx, orderID)
	if err != nil {
		return fmt.Errorf("orders: load order %s: %w", orderID, err)
	}
	if order.Status != model.OrderAwaitingDNS {
		return fmt.Errorf("%w: %s is %s", ErrInvalidOrder, orderID, order.Status)
	}
	order.Status = model.OrderQueued
	order.Error = ""
	order.UpdatedAt = w.now().UTC()
	if err := w.store.UpdateOrder(ctx, order); err != nil {
		return fmt.Errorf("orders: resume order: %w", err)
	}
	tracing.Emit(ctx, tracing.LevelInfo, "order.continue", tracing.Str("order_id", order.ID))
	return nil
}

// Cancel marks an order canceled and cleans up challenges.
func (w *Worker) Cancel(ctx context.Context, orderID string) error {
	if w == nil || w.store == nil {
		return errors.New("orders: store is not configured")
	}
	order, err := w.store.GetOrder(ctx, orderID)
	if err != nil {
		return fmt.Errorf("orders: load order %s: %w", orderID, err)
	}
	switch order.Status {
	case model.OrderValid, model.OrderInvalid, model.OrderExpired, model.OrderCanceled:
		return nil
	}
	order.Status = model.OrderCanceled
	order.Error = "canceled by operator"
	order.UpdatedAt = w.now().UTC()
	if err := w.store.UpdateOrder(ctx, order); err != nil {
		return fmt.Errorf("orders: cancel: %w", err)
	}
	if w.metrics != nil {
		w.metrics.ObserveOrder(string(order.Status), string(order.ChallengeType))
	}
	tracing.Emit(ctx, tracing.LevelInfo, "order.cancel", tracing.Str("order_id", order.ID))
	return nil
}

func (w *Worker) fail(ctx context.Context, order *model.Order, cause error) error {
	if order == nil {
		return cause
	}
	order.Error = clip(cause.Error(), 2000)
	order.UpdatedAt = w.now().UTC()
	if order.Attempts < w.maxAttempts {
		// Keep the order runnable so the next scan retries it. Invalid ACME
		// states settle after max_attempts instead of retrying forever.
		order.Status = model.OrderQueued
		if err := w.store.UpdateOrder(ctx, order); err != nil {
			return fmt.Errorf("orders: queue retry: %w (original: %v)", err, cause)
		}
		tracing.EmitError(ctx, "order.process.retry", cause,
			tracing.Str("order_id", order.ID),
			tracing.Int("attempt", int64(order.Attempts)),
		)
		w.logger.Warn("order attempt failed; retry queued",
			"order_id", order.ID, "attempt", order.Attempts, "max_attempts", w.maxAttempts, "error", cause)
		return cause
	}
	order.Status = model.OrderInvalid
	if err := w.store.UpdateOrder(ctx, order); err != nil {
		return fmt.Errorf("orders: mark invalid: %w (original: %v)", err, cause)
	}
	if w.metrics != nil {
		w.metrics.ObserveOrder(string(order.Status), string(order.ChallengeType))
	}
	tracing.EmitError(ctx, "order.process.error", cause,
		tracing.Str("order_id", order.ID),
		tracing.Int("attempt", int64(order.Attempts)),
	)
	w.logger.Warn("order failed", "order_id", order.ID, "attempt", order.Attempts, "error", cause)
	return cause
}

func newOrderID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("ord_%d", time.Now().UnixNano())
	}
	return "ord_" + hex.EncodeToString(raw[:])
}

// normalizeNames applies the shared DNS-name validation used at every
// issuance boundary. The order API must not accept names that the issuer or
// certificate repository would later reject: doing so burns ACME rate limits
// and retry attempts on input that can never succeed.
func normalizeNames(names []string) ([]string, error) {
	// Drop blank entries first: a request that is only whitespace is reported as
	// "at least one domain is required" rather than as an empty name.
	filtered := make([]string, 0, len(names))
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			continue
		}
		filtered = append(filtered, name)
	}
	if len(filtered) == 0 {
		return nil, fmt.Errorf("%w: %w: at least one domain is required", ErrInvalidOrder, certutil.ErrInvalid)
	}
	// Reuse the shared certificate-name validation. Orders are the entry point
	// for operator-supplied names, so they must be rejected here rather than
	// failing later at the ACME server or, worse, being stored as-is.
	out, err := certutil.NormalizeNames(filtered)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidOrder, err)
	}
	return out, nil
}

// orderCreateKey identifies one in-flight creation request. Concurrent callers
// that submit the same account, challenge, provider, and SAN set must not race
// into duplicate ACME orders/certificates.
func orderCreateKey(accountID string, challenge protocol.ChallengeType, provider string, names []string) string {
	return accountID + "\x00" + string(challenge) + "\x00" + provider + "\x00" + strings.Join(names, "\x00")
}

func (w *Worker) beginCreate(key string) bool {
	w.createMu.Lock()
	defer w.createMu.Unlock()
	if _, busy := w.creating[key]; busy {
		return false
	}
	if w.creating == nil {
		w.creating = make(map[string]struct{})
	}
	w.creating[key] = struct{}{}
	return true
}

func (w *Worker) endCreate(key string) {
	w.createMu.Lock()
	defer w.createMu.Unlock()
	delete(w.creating, key)
}

func clip(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	return value[:limit]
}
