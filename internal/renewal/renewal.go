// Package renewal schedules certificate renewal using expiry windows and ARI.
//
// The scheduler has two responsibilities:
//
//   - scan active certificates and create at most one active renewal row per
//     certificate (scheduled / running);
//   - execute due renewals by issuing a fresh certificate and persisting it as
//     the next immutable version.
//
// The actual persistence is delegated to a CertificateSaver so this package
// stays independent from the on-disk certificate layout. In production the
// saver is *certrepo.Service.
package renewal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

const (
	defaultBefore          = 30 * 24 * time.Hour
	defaultCheckInterval   = 5 * time.Minute
	defaultRequestCooldown = 24 * time.Hour
	defaultKeyType         = protocol.KeyTypeECDSAP256
	defaultChallenge       = protocol.ChallengeDNS01
	maxRenewalError        = 2000
	defaultConcurrency     = 8
	maxConcurrency         = 64
)

var (
	// ErrRateLimited is returned when an agent asks to renew a healthy
	// certificate again inside the request cooldown window.
	ErrRateLimited = errors.New("renewal: agent renewal request rate limited")
	// ErrNoCertificateSaver is returned when a renewal cannot persist its new
	// version.
	ErrNoCertificateSaver = errors.New("renewal: certificate saver is not configured")
	// ErrInactiveCertificate is returned when a renewal targets a certificate
	// that is no longer active.
	ErrInactiveCertificate = errors.New("renewal: certificate is not active")
)

// CertificateSaver persists an issued certificate as a new version. It is
// implemented by *certrepo.Service.
type CertificateSaver interface {
	SaveIssued(ctx context.Context, result *acme.IssueResult, meta certrepo.IssueMeta) (*model.Certificate, error)
}

// CertificateGC optionally removes old versions after a successful renewal.
type CertificateGC interface {
	GC(ctx context.Context, certID string, keep int) error
}

// ARIProvider supplies the ACME Renewal Information suggested window. The
// scheduler falls back to the expiry/proportional window when it is nil.
type ARIProvider interface {
	RenewalWindow(ctx context.Context, cert *model.Certificate, names []string) (start time.Time, err error)
}

// Metrics is the subset of telemetry.Metrics used by the scheduler.
type Metrics interface {
	ObserveRenewal(result string)
}

// Options configures the renewal scheduler. Zero values receive safe defaults.
type Options struct {
	// Before is the renewal lead time. Defaults to 30 days.
	Before time.Duration
	// CheckInterval is the scan cadence used by Run. Defaults to 5 minutes.
	CheckInterval time.Duration
	// RetryBackoff is the failure retry schedule. Defaults to 15m, 1h, 6h, 24h.
	RetryBackoff []time.Duration
	// RequestCooldown limits agent-triggered renewals for healthy certificates.
	RequestCooldown time.Duration
	// KeyType is used when a certificate row has no explicit key type.
	KeyType protocol.KeyType
	// Challenge selects DNS-01 or HTTP-01 for automatic orders.
	Challenge protocol.ChallengeType
	// DNSProvider names the configured provider for DNS-01.
	DNSProvider string
	// AccountID selects a specific CA account; empty uses the issuer default.
	AccountID string
	// Saver persists issued versions. Execute requires it.
	Saver CertificateSaver
	// GC is optional post-renewal version cleanup.
	GC CertificateGC
	// Metrics receives renewal counters.
	Metrics Metrics
	// Alerts receives failure notifications. Nil disables alerting.
	Alerts alerts.Notifier
	// AlertRules is the expiry ladder evaluated by ExpiryTick. An empty list
	// disables expiry warnings.
	AlertRules []alerts.Rule
	// AlertMinInterval mirrors alerts.min_interval. It suppresses repeated
	// alert.renewal.failed trace events for the same certificate so renewal
	// retries cannot amplify trace traffic. Zero disables suppression, matching
	// Webhook.MinInterval; cmd/warden-server passes the effective config value
	// (default 1h).
	AlertMinInterval time.Duration
	// ARI optionally supplies RFC 9773 suggested windows.
	ARI ARIProvider
	// Concurrency bounds how many due renewals ProcessDue executes at once.
	// Defaults to 8. Parallelism overlaps certificate fsyncs and ACME round
	// trips while keeping the batch well below CA rate limits.
	Concurrency int
	// Logger receives scheduler diagnostics. Nil uses slog.Default().
	Logger *slog.Logger
	// Now is injectable for deterministic tests.
	Now func() time.Time
}

// Scheduler scans certificates and executes due renewal work.
type Scheduler struct {
	store            store.Store
	issuer           acme.Issuer
	before           time.Duration
	checkInterval    time.Duration
	retryBackoff     []time.Duration
	requestCooldown  time.Duration
	keyType          protocol.KeyType
	challenge        protocol.ChallengeType
	dnsProvider      string
	accountID        string
	saver            CertificateSaver
	gc               CertificateGC
	metrics          Metrics
	alerts           alerts.Notifier
	alertRules       []alerts.Rule
	alertMinInterval time.Duration
	concurrency      int
	expiryMu         sync.Mutex
	expirySent       map[string]string
	traceMu          sync.Mutex
	traceLast        map[string]time.Time
	ari              ARIProvider
	logger           *slog.Logger
	now              func() time.Time
}

// NewScheduler constructs a renewal scheduler with the historical signature.
func NewScheduler(s store.Store, issuer acme.Issuer, before time.Duration) *Scheduler {
	return NewSchedulerWithOptions(s, issuer, Options{Before: before})
}

// NewSchedulerWithOptions constructs a fully configured scheduler.
func NewSchedulerWithOptions(s store.Store, issuer acme.Issuer, opts Options) *Scheduler {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	before := opts.Before
	if before <= 0 {
		before = defaultBefore
	}
	interval := opts.CheckInterval
	if interval <= 0 {
		interval = defaultCheckInterval
	}
	backoff := append([]time.Duration(nil), opts.RetryBackoff...)
	if len(backoff) == 0 {
		backoff = []time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour}
	}
	cooldown := opts.RequestCooldown
	if cooldown <= 0 {
		cooldown = defaultRequestCooldown
	}
	keyType := opts.KeyType
	if keyType == "" {
		keyType = defaultKeyType
	}
	challenge := opts.Challenge
	if challenge == "" {
		challenge = defaultChallenge
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}
	if concurrency > maxConcurrency {
		concurrency = maxConcurrency
	}
	return &Scheduler{
		store:            s,
		issuer:           issuer,
		before:           before,
		checkInterval:    interval,
		retryBackoff:     backoff,
		requestCooldown:  cooldown,
		keyType:          keyType,
		challenge:        challenge,
		dnsProvider:      opts.DNSProvider,
		accountID:        opts.AccountID,
		saver:            opts.Saver,
		gc:               opts.GC,
		metrics:          opts.Metrics,
		alerts:           opts.Alerts,
		alertRules:       append([]alerts.Rule(nil), opts.AlertRules...),
		alertMinInterval: opts.AlertMinInterval,
		concurrency:      concurrency,
		expirySent:       make(map[string]string),
		traceLast:        make(map[string]time.Time),
		ari:              opts.ARI,
		logger:           logger,
		now:              now,
	}
}

// SetClock replaces the scheduler clock. It is primarily useful in tests.
func (s *Scheduler) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// SetCertificateSaver wires the persistence layer after construction.
func (s *Scheduler) SetCertificateSaver(saver CertificateSaver) { s.saver = saver }

// SetMetrics wires renewal metrics after construction.
func (s *Scheduler) SetMetrics(metrics Metrics) { s.metrics = metrics }

// SetAlerts wires failure notifications after construction.
func (s *Scheduler) SetAlerts(notifier alerts.Notifier) { s.alerts = notifier }

// SetAlertRules replaces the expiry rule ladder after construction.
func (s *Scheduler) SetAlertRules(rules []alerts.Rule) {
	s.alertRules = append([]alerts.Rule(nil), rules...)
}

// SetARI wires an ARI provider after construction.
func (s *Scheduler) SetARI(ari ARIProvider) { s.ari = ari }

// Run scans until the context is canceled.
func (s *Scheduler) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.runOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
		s.logger.Warn("renewal: initial scan failed", "error", err)
	}
	ticker := time.NewTicker(s.checkInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := s.runOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
				s.logger.Warn("renewal: scan failed", "error", err)
			}
		}
	}
}

func (s *Scheduler) runOnce(ctx context.Context) error {
	now := s.now().UTC()
	var errs []error
	if err := s.Tick(ctx, now); err != nil {
		errs = append(errs, err)
	}
	if err := s.ProcessDue(ctx, now); err != nil {
		errs = append(errs, err)
	}
	if err := s.ExpiryTick(ctx, now); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// ExpiryTick scans certificates inside the widest expiry rule window and emits
// one warning when a certificate first crosses each severity threshold. The
// last-sent rule is tracked in memory, so a restart can re-send one warning per
// certificate but steady-state scans stay quiet. Certificates that are renewed
// or removed drop out of the window and their state is forgotten.
func (s *Scheduler) ExpiryTick(ctx context.Context, now time.Time) error {
	if s == nil || s.store == nil {
		return errors.New("renewal: store is not configured")
	}
	if len(s.alertRules) == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.now().UTC()
	}
	ctx, _ = tracing.Start(ctx, "renewal.expiry_tick")
	defer tracing.End(ctx)
	window := time.Duration(alerts.MaxDaysBefore(s.alertRules)) * 24 * time.Hour
	certs, err := s.store.ListExpiring(ctx, now.Add(window))
	if err != nil {
		return fmt.Errorf("renewal: list expiring certificates for alerts: %w", err)
	}

	s.expiryMu.Lock()
	defer s.expiryMu.Unlock()
	if s.expirySent == nil {
		s.expirySent = make(map[string]string)
	}
	matched := make(map[string]string, len(certs))
	for _, cert := range certs {
		if cert == nil || cert.Status != model.CertificateActive {
			continue
		}
		rule, daysLeft, ok := alerts.EvaluateExpiry(cert.NotAfter, now, s.alertRules)
		if !ok {
			continue
		}
		matched[cert.ID] = rule.Name
		if s.expirySent[cert.ID] == rule.Name {
			continue
		}
		notAfter := cert.NotAfter.UTC()
		event := alerts.Event{
			Type:          alerts.EventExpiryWarning,
			Severity:      rule.Severity,
			Title:         fmt.Sprintf("certificate expiring in %d days: %s", daysLeft, cert.PrimaryDomain),
			Message:       fmt.Sprintf("certificate %s (%s) has %d day(s) left and matched rule %s", cert.PrimaryDomain, cert.ID, daysLeft, rule.Name),
			CertificateID: cert.ID,
			PrimaryDomain: cert.PrimaryDomain,
			Rule:          rule.Name,
			NotAfter:      &notAfter,
			DaysLeft:      &daysLeft,
		}
		// Publish the attempt before delivery so a failed webhook still leaves a
		// trace event operators can correlate with the retry. Only the
		// last-sent rule state is gated on delivery: a failure retries the same
		// tier on the next tick instead of silently marking it delivered.
		alerts.Trace(ctx, event)
		if s.alerts != nil {
			if err := s.alerts.Notify(context.WithoutCancel(ctx), event); err != nil {
				s.logger.Warn("renewal: expiry alert notification failed", "cert_id", cert.ID, "rule", rule.Name, "error", err)
				continue
			}
		}
		s.expirySent[cert.ID] = rule.Name
	}
	for certID := range s.expirySent {
		if _, ok := matched[certID]; !ok {
			delete(s.expirySent, certID)
		}
	}
	if lifecycle, ok := s.alerts.(alerts.RecoveryNotifier); ok {
		if err := lifecycle.ReconcileExpiry(context.WithoutCancel(ctx), matched); err != nil {
			s.logger.Warn("renewal: expiry recovery notification failed", "error", err)
		}
		if err := lifecycle.Tick(context.WithoutCancel(ctx)); err != nil {
			s.logger.Warn("renewal: alert lifecycle tick failed", "error", err)
		}
	}
	return nil
}

// Tick performs one scan at the supplied time. Certificates inside the lead
// window get one scheduled renewal; the partial unique index guarantees that
// repeated scans cannot enqueue duplicates.
func (s *Scheduler) Tick(ctx context.Context, now time.Time) error {
	if s == nil || s.store == nil {
		return errors.New("renewal: store is not configured")
	}
	started := time.Now()
	defer func() {
		if observer, ok := s.metrics.(interface{ ObserveSchedulerTick(time.Duration) }); ok {
			observer.ObserveSchedulerTick(time.Since(started))
		}
	}()
	if now.IsZero() {
		now = s.now().UTC()
	}
	ctx, _ = tracing.Start(ctx, "renewal.tick")
	defer tracing.End(ctx)
	certs, err := s.store.ListExpiring(ctx, now.Add(s.before))
	if err != nil {
		return fmt.Errorf("renewal: list expiring certificates: %w", err)
	}
	var errs []error
	for _, cert := range certs {
		if cert == nil || cert.Status != model.CertificateActive {
			continue
		}
		due, err := s.ARIDecision(ctx, cert.ID)
		if err != nil {
			// A broken ARI response must not block the normal expiry fallback.
			s.logger.Warn("renewal: ARI decision failed", "cert_id", cert.ID, "error", err)
			due = s.fallbackDue(cert)
		}
		if due.After(now) {
			continue
		}
		trigger := model.RenewalTriggerScheduler
		if s.ari != nil {
			trigger = model.RenewalTriggerARI
		}
		if _, err := s.Schedule(ctx, cert.ID, trigger, now); err != nil {
			errs = append(errs, fmt.Errorf("renewal: schedule %s: %w", cert.ID, err))
		}
	}
	return errors.Join(errs...)
}

// Schedule creates a renewal row, relying on the partial unique index to avoid
// duplicate active renewals. If a scheduled/running renewal already exists it
// is returned unchanged, making Schedule idempotent.
func (s *Scheduler) Schedule(ctx context.Context, certID string, trigger model.RenewalTrigger, at time.Time) (*model.Renewal, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("renewal: store is not configured")
	}
	if strings.TrimSpace(certID) == "" {
		return nil, errors.New("renewal: certificate id is required")
	}
	cert, err := s.store.GetCertificate(ctx, certID)
	if err != nil {
		return nil, fmt.Errorf("renewal: load certificate %s: %w", certID, err)
	}
	if cert.Status != model.CertificateActive {
		return nil, fmt.Errorf("%w: %s", ErrInactiveCertificate, certID)
	}
	existing, err := s.store.GetActiveRenewal(ctx, certID)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("renewal: check active renewal: %w", err)
	}
	now := s.now().UTC()
	if at.IsZero() {
		at = now
	}
	r := &model.Renewal{
		ID:            newRenewalID(),
		CertificateID: certID,
		Trigger:       trigger,
		Status:        model.RenewalScheduled,
		ScheduledAt:   at.UTC(),
		CreatedAt:     now,
	}
	if err := s.store.CreateRenewal(ctx, r); err != nil {
		if errors.Is(err, store.ErrConflict) {
			// A concurrent scanner won the race; return the active row.
			if active, activeErr := s.store.GetActiveRenewal(ctx, certID); activeErr == nil {
				return active, nil
			}
		}
		return nil, fmt.Errorf("renewal: create renewal: %w", err)
	}
	tracing.Emit(ctx, tracing.LevelInfo, "renewal.scheduled",
		tracing.Str("cert_id", certID),
		tracing.Str("trigger", string(trigger)),
		tracing.Str("renewal_id", r.ID),
	)
	return r, nil
}

// RequestFromAgent handles an agent-triggered early renewal request. A healthy
// certificate can only be requested once per cooldown window; critical
// certificates (<= 7 days) bypass the cooldown so operators are not blocked by
// an earlier request.
//
// daysLeft is advisory and intentionally ignored. The remaining lifetime is
// derived from the stored certificate so a caller cannot claim a critical
// certificate (for example days_left=1) to bypass the request cooldown and
// force repeated ACME orders.
func (s *Scheduler) RequestFromAgent(ctx context.Context, certID, agentID, reason string, daysLeft int) (*model.Renewal, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("renewal: store is not configured")
	}
	cert, err := s.store.GetCertificate(ctx, certID)
	if err != nil {
		return nil, fmt.Errorf("renewal: load certificate %s: %w", certID, err)
	}
	if cert.Status != model.CertificateActive {
		return nil, fmt.Errorf("%w: %s", ErrInactiveCertificate, certID)
	}
	now := s.now().UTC()
	// Round up like EvaluateExpiry so "7d 12h left" is not treated as an
	// already-critical certificate.
	daysLeft = int(math.Ceil(cert.NotAfter.Sub(now).Hours() / 24))
	active, err := s.store.GetActiveRenewal(ctx, certID)
	if err == nil {
		return active, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("renewal: check active renewal: %w", err)
	}
	if daysLeft > 7 {
		history, err := s.store.ListRenewals(ctx, certID)
		if err != nil {
			return nil, fmt.Errorf("renewal: list renewal history: %w", err)
		}
		for _, prior := range history {
			if prior.Trigger != model.RenewalTriggerAgent {
				continue
			}
			if now.Sub(prior.CreatedAt) < s.requestCooldown {
				return nil, fmt.Errorf("%w: cert=%s last_request=%s", ErrRateLimited, certID, prior.CreatedAt.Format(time.RFC3339))
			}
			break
		}
	}
	r, err := s.Schedule(ctx, certID, model.RenewalTriggerAgent, now)
	if err != nil {
		return nil, err
	}
	s.logger.Info("renewal: agent request accepted",
		"cert_id", certID,
		"agent_id", agentID,
		"days_left", daysLeft,
		"reason", clip(reason, 200),
		"renewal_id", r.ID,
	)
	return r, nil
}

// ARIDecision returns the next ARI-recommended renewal time. Without an ARI
// provider it falls back to max(30 days, one third of certificate lifetime)
// before NotAfter.
func (s *Scheduler) ARIDecision(ctx context.Context, certID string) (time.Time, error) {
	if s == nil || s.store == nil {
		return time.Time{}, errors.New("renewal: store is not configured")
	}
	cert, err := s.store.GetCertificate(ctx, certID)
	if err != nil {
		return time.Time{}, fmt.Errorf("renewal: load certificate %s: %w", certID, err)
	}
	if s.ari != nil {
		names, err := s.store.ListCertificateNames(ctx, certID)
		if err != nil {
			return time.Time{}, fmt.Errorf("renewal: load names: %w", err)
		}
		start, err := s.ari.RenewalWindow(ctx, cert, names)
		if err != nil {
			return time.Time{}, err
		}
		if start.IsZero() {
			return time.Time{}, errors.New("renewal: ARI returned an empty window")
		}
		return start.UTC(), nil
	}
	return s.fallbackDue(cert), nil
}

func (s *Scheduler) fallbackDue(cert *model.Certificate) time.Time {
	lead := s.before
	if cert != nil && cert.NotAfter.After(cert.NotBefore) {
		if third := cert.NotAfter.Sub(cert.NotBefore) / 3; third > lead {
			lead = third
		}
	}
	if cert == nil {
		return s.now().UTC()
	}
	return cert.NotAfter.Add(-lead).UTC()
}

// ProcessDue executes every scheduled renewal whose time has arrived.
func (s *Scheduler) ProcessDue(ctx context.Context, now time.Time) error {
	if s == nil || s.store == nil {
		return errors.New("renewal: store is not configured")
	}
	if now.IsZero() {
		now = s.now().UTC()
	}
	due, err := s.store.ListDueRenewals(ctx, now, 100)
	if err != nil {
		return fmt.Errorf("renewal: list due renewals: %w", err)
	}
	return s.processDue(ctx, due)
}

// processDue executes one due batch. Each row targets a distinct certificate
// (the partial unique index allows one active renewal per certificate), so a
// bounded worker pool can overlap certificate issuance and the fsync-heavy
// persistence step without creating duplicate versions. The serial path is
// kept for single-row batches and Concurrency <= 1.
func (s *Scheduler) processDue(ctx context.Context, due []*model.Renewal) error {
	if len(due) == 0 {
		return nil
	}
	if len(due) == 1 || s.concurrency <= 1 {
		var errs []error
		for _, r := range due {
			if err := s.Execute(ctx, r.ID); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return err
				}
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}

	workers := s.concurrency
	if workers > len(due) {
		workers = len(due)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan *model.Renewal)
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		errs   []error
		stopAt error
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range jobs {
				if runCtx.Err() != nil {
					return
				}
				err := s.Execute(runCtx, r.ID)
				if err == nil {
					continue
				}
				mu.Lock()
				errs = append(errs, err)
				// A canceled context means shutdown, not a certificate
				// failure. Stop the batch and surface that cause, matching the
				// historical serial behaviour.
				if stopAt == nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
					stopAt = err
					cancel()
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, r := range due {
		select {
		case jobs <- r:
		case <-runCtx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if stopAt != nil {
		return stopAt
	}
	return errors.Join(errs...)
}

// Execute runs one renewal: mark running, issue a replacement certificate,
// persist it as the next version, and record the outcome. Failures schedule a
// retry according to the configured backoff.
func (s *Scheduler) Execute(ctx context.Context, renewalID string) (err error) {
	if s == nil || s.store == nil {
		return errors.New("renewal: store is not configured")
	}
	r, err := s.store.GetRenewal(ctx, renewalID)
	if err != nil {
		return fmt.Errorf("renewal: load renewal %s: %w", renewalID, err)
	}
	switch r.Status {
	case model.RenewalSucceeded, model.RenewalFailed, model.RenewalSkipped:
		return nil
	}
	now := s.now().UTC()
	if r.ScheduledAt.After(now) {
		return nil
	}
	// Count every attempt from here on, including early failures such as a
	// corrupt certificate row. Skipped renewals opt out explicitly below. The
	// named return lets the deferred observer see the final outcome.
	attemptStarted := time.Now()
	countAttempt := true
	defer func() {
		if countAttempt {
			s.observeRenewalAttempt(ctx, err, time.Since(attemptStarted))
		}
	}()
	cert, err := s.store.GetCertificate(ctx, r.CertificateID)
	if err != nil {
		return s.fail(ctx, r, now, fmt.Errorf("load certificate: %w", err))
	}
	if cert.Status != model.CertificateActive {
		r.Status = model.RenewalSkipped
		r.FinishedAt = &now
		r.Error = "certificate is not active"
		if updateErr := s.store.UpdateRenewal(ctx, r); updateErr != nil {
			return fmt.Errorf("renewal: mark skipped: %w", updateErr)
		}
		countAttempt = false
		return nil
	}
	names, err := s.store.ListCertificateNames(ctx, r.CertificateID)
	if err != nil {
		return s.fail(ctx, r, now, fmt.Errorf("load certificate names: %w", err))
	}
	if len(names) == 0 {
		names = []string{cert.PrimaryDomain}
	}
	if s.issuer == nil {
		return s.fail(ctx, r, now, errors.New("issuer is not configured"))
	}
	if s.saver == nil {
		return s.fail(ctx, r, now, ErrNoCertificateSaver)
	}

	started := now
	r.Status = model.RenewalRunning
	r.StartedAt = &started
	r.FinishedAt = nil
	r.Error = ""
	if err := s.store.UpdateRenewal(ctx, r); err != nil {
		return fmt.Errorf("renewal: mark running: %w", err)
	}
	ctx, _ = tracing.Start(ctx, "renewal.execute")
	defer tracing.End(ctx)
	tracing.Emit(ctx, tracing.LevelInfo, "renewal.execute.start",
		tracing.Str("cert_id", r.CertificateID),
		tracing.Str("renewal_id", r.ID),
		tracing.Str("trigger", string(r.Trigger)),
		tracing.Int("names", int64(len(names))),
	)

	keyType := cert.KeyType
	if keyType == "" {
		keyType = s.keyType
	}
	result, issueErr := s.issuer.Issue(ctx, acme.IssueRequest{
		AccountID:      s.accountID,
		Names:          names,
		KeyType:        keyType,
		Challenge:      s.challenge,
		DNSProvider:    s.dnsProvider,
		IdempotencyKey: r.ID,
	})
	if issueErr != nil {
		return s.fail(ctx, r, s.now().UTC(), fmt.Errorf("issue: %w", issueErr))
	}
	saved, saveErr := s.saver.SaveIssued(ctx, result, certrepo.IssueMeta{
		CertificateID: cert.ID,
		PrimaryDomain: cert.PrimaryDomain,
		Names:         names,
		KeyType:       keyType,
	})
	if saveErr != nil {
		return s.fail(ctx, r, s.now().UTC(), fmt.Errorf("save version: %w", saveErr))
	}
	finished := s.now().UTC()
	r.Status = model.RenewalSucceeded
	r.FinishedAt = &finished
	r.Error = ""
	if err := s.store.UpdateRenewal(ctx, r); err != nil {
		return fmt.Errorf("renewal: mark succeeded: %w", err)
	}
	if s.gc != nil {
		if gcErr := s.gc.GC(ctx, cert.ID, 3); gcErr != nil {
			s.logger.Warn("renewal: version GC failed", "cert_id", cert.ID, "error", gcErr)
		}
	}
	tracing.Emit(ctx, tracing.LevelInfo, "renewal.execute.done",
		tracing.Str("cert_id", saved.ID),
		tracing.Str("renewal_id", r.ID),
		tracing.Int("version", int64(saved.CurrentVersion)),
		tracing.Str("fingerprint_sha256", saved.FingerprintSHA256),
	)
	if lifecycle, ok := s.alerts.(alerts.RecoveryNotifier); ok {
		if err := lifecycle.ResolveRenewal(context.WithoutCancel(ctx), cert.ID, "renewal "+r.ID+" succeeded"); err != nil {
			s.logger.Warn("renewal: recovery notification failed", "cert_id", cert.ID, "error", err)
		}
	}
	return nil
}

// observeRenewalAttempt emits the result counter and duration gauge for one
// attempt. An interruption (parent context cancelled or past deadline) is not a
// certificate outcome, so it deliberately produces no sample; that preserves
// the historical "shutdown is not a failure" semantics.
func (s *Scheduler) observeRenewalAttempt(ctx context.Context, err error, elapsed time.Duration) {
	if s == nil || s.metrics == nil {
		return
	}
	result := renewalOutcome(ctx, err)
	if result == "" {
		return
	}
	s.metrics.ObserveRenewal(result)
	if observer, ok := s.metrics.(interface {
		ObserveRenewalDuration(result string, d time.Duration)
	}); ok {
		observer.ObserveRenewalDuration(result, elapsed)
	}
}

// renewalOutcome classifies one attempt. An empty result means "do not count".
func renewalOutcome(ctx context.Context, err error) string {
	if ctx != nil && ctx.Err() != nil {
		return ""
	}
	if err == nil {
		return string(model.RenewalSucceeded)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return string(model.RenewalFailed)
}

func (s *Scheduler) fail(ctx context.Context, r *model.Renewal, now time.Time, cause error) error {
	if r == nil {
		return cause
	}
	if ctx.Err() != nil {
		// A shutdown is not a certificate failure. Leave the renewal scheduled
		// so the next process can pick it up immediately.
		updateCtx := context.WithoutCancel(ctx)
		r.Status = model.RenewalScheduled
		r.StartedAt = nil
		r.ScheduledAt = now
		r.Error = clip("interrupted: "+cause.Error(), maxRenewalError)
		if err := s.store.UpdateRenewal(updateCtx, r); err != nil {
			s.logger.Warn("renewal: reset after interruption failed", "renewal_id", r.ID, "error", err)
		}
		return ctx.Err()
	}
	r.Status = model.RenewalFailed
	finished := now
	r.FinishedAt = &finished
	r.Error = clip(cause.Error(), maxRenewalError)
	// A persistence failure must not suppress the failure signal. Operators
	// still get the metric, trace event, and alert, with the storage error
	// folded into the cause; the returned error remains the original failure.
	persistErr := s.store.UpdateRenewal(ctx, r)
	alertCause := cause
	if persistErr != nil {
		alertCause = fmt.Errorf("%v (persist failure: %w)", cause, persistErr)
	}
	tracing.EmitError(ctx, "renewal.execute.error", alertCause,
		tracing.Str("cert_id", r.CertificateID),
		tracing.Str("renewal_id", r.ID),
	)
	s.logger.Warn("renewal failed", "cert_id", r.CertificateID, "renewal_id", r.ID, "error", cause, "persist_error", persistErr)

	// Load the certificate before alerting so the payload can include the
	// expiry information operators need to triage the failure. A missing or
	// unreadable certificate must still produce an alert keyed by the renewal's
	// certificate ID instead of failing silently.
	cert, certErr := s.store.GetCertificate(ctx, r.CertificateID)
	s.notifyFailure(ctx, r, cert, alertCause, now)

	// Schedule a retry unless the certificate is already expired. The failed
	// row no longer occupies the unique active slot.
	if certErr == nil && cert != nil && cert.Status == model.CertificateActive && cert.NotAfter.After(now) {
		delay := s.retryDelay(ctx, r.CertificateID)
		if _, retryErr := s.Schedule(ctx, r.CertificateID, r.Trigger, now.Add(delay)); retryErr != nil {
			s.logger.Warn("renewal: schedule retry failed", "cert_id", r.CertificateID, "error", retryErr)
		}
	}
	if persistErr != nil {
		return fmt.Errorf("renewal: mark failed: %w (original: %v)", persistErr, cause)
	}
	return cause
}

// notifyFailure emits the renewal failure event. cert may be nil when the
// certificate row cannot be loaded (for example a corrupt or partially
// restored database); in that case the event keeps the certificate ID and the
// error but omits expiry-derived fields so the failure is still not silent.
func (s *Scheduler) notifyFailure(ctx context.Context, r *model.Renewal, cert *model.Certificate, cause error, now time.Time) {
	if r == nil {
		return
	}
	severity := "error"
	title := "certwarden renewal failed: " + r.CertificateID
	message := fmt.Sprintf("renewal %s for certificate %s failed: %v", r.ID, r.CertificateID, cause)
	event := alerts.Event{
		Type:          alerts.EventRenewalFailed,
		Severity:      severity,
		Title:         title,
		Message:       message,
		CertificateID: r.CertificateID,
		RenewalID:     r.ID,
		Trigger:       string(r.Trigger),
		Error:         clip(cause.Error(), 1000),
	}
	if cert != nil {
		// Round up to whole days, matching alerts.EvaluateExpiry and the
		// documented ">7d error, <=7d critical" boundary: 7d12h is still an
		// error, not critical.
		daysLeft := int(math.Ceil(cert.NotAfter.Sub(now).Hours() / 24))
		if daysLeft <= 7 {
			severity = "critical"
		}
		notAfter := cert.NotAfter.UTC()
		event.Severity = severity
		event.Title = "certwarden renewal failed: " + cert.PrimaryDomain
		event.Message = fmt.Sprintf("renewal %s for %s failed: %v", r.ID, cert.PrimaryDomain, cause)
		event.PrimaryDomain = cert.PrimaryDomain
		event.NotAfter = &notAfter
		event.DaysLeft = &daysLeft
	}
	// Publish the failure to tracekit even when no notification channel is
	// configured, so operators always have an event to correlate with the
	// renewal row and metrics. Reuse the webhook's min_interval so a retry
	// storm cannot multiply trace traffic as well.
	s.traceRenewalFailure(ctx, event, now)
	if s.alerts == nil {
		return
	}
	if err := s.alerts.Notify(context.WithoutCancel(ctx), event); err != nil {
		s.logger.Warn("renewal: alert notification failed", "cert_id", r.CertificateID, "error", err)
	}
}

// traceRenewalFailure emits one alert.renewal.failed trace event per
// type+certificate inside the configured alert interval. It mirrors
// Webhook.Notify's dedupe key and boundary semantics: a zero interval disables
// suppression, and an event exactly on the boundary is allowed.
func (s *Scheduler) traceRenewalFailure(ctx context.Context, event alerts.Event, now time.Time) {
	if s == nil {
		return
	}
	if s.alertMinInterval > 0 {
		if now.IsZero() {
			now = s.now()
		}
		now = now.UTC()
		key := event.Type + "\x00" + event.CertificateID
		s.traceMu.Lock()
		if s.traceLast == nil {
			s.traceLast = make(map[string]time.Time)
		}
		last, ok := s.traceLast[key]
		if ok && now.Sub(last) < s.alertMinInterval {
			s.traceMu.Unlock()
			return
		}
		s.traceLast[key] = now
		s.traceMu.Unlock()
	}
	alerts.Trace(ctx, event)
}

func (s *Scheduler) retryDelay(ctx context.Context, certID string) time.Duration {
	history, err := s.store.ListRenewals(ctx, certID)
	if err != nil {
		return s.retryBackoff[0]
	}
	failures := 0
	for _, prior := range history {
		switch prior.Status {
		case model.RenewalFailed:
			failures++
		case model.RenewalSucceeded, model.RenewalSkipped:
			return s.backoffFor(failures)
		}
	}
	if failures == 0 {
		failures = 1
	}
	return s.backoffFor(failures)
}

func (s *Scheduler) backoffFor(failures int) time.Duration {
	if len(s.retryBackoff) == 0 {
		return 15 * time.Minute
	}
	if failures < 1 {
		failures = 1
	}
	if failures > len(s.retryBackoff) {
		failures = len(s.retryBackoff)
	}
	return s.retryBackoff[failures-1]
}

func newRenewalID() string {
	var raw [10]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("ren_%d", time.Now().UnixNano())
	}
	return "ren_" + hex.EncodeToString(raw[:])
}

func clip(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	return value[:limit]
}
