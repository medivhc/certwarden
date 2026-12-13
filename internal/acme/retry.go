package acme

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net"
	"net/http"
	"sync"
	"time"

	legoacme "github.com/go-acme/lego/v4/acme"
)

// ErrCAUnavailable is returned when a CA is skipped because its circuit
// breaker is open. It is a degradation signal, not a permanent configuration
// error.
var ErrCAUnavailable = errors.New("acme: certificate authority temporarily unavailable")

// RetryPolicy controls retries inside one CA attempt. The zero value performs a
// single attempt, preserving the historical behaviour for callers that do not
// opt in.
type RetryPolicy struct {
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	Multiplier     float64
	Jitter         float64
}

func (p RetryPolicy) withDefaults() RetryPolicy {
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = 1
	}
	if p.InitialBackoff <= 0 {
		p.InitialBackoff = time.Second
	}
	if p.MaxBackoff <= 0 {
		p.MaxBackoff = 10 * time.Second
	}
	if p.Multiplier < 1 {
		p.Multiplier = 2
	}
	if p.Jitter < 0 {
		p.Jitter = 0
	}
	if p.Jitter > 1 {
		p.Jitter = 1
	}
	return p
}

// delay returns the backoff before attempt n+1. attempt is 1-based.
func (p RetryPolicy) delay(attempt int, random float64) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	base := float64(p.InitialBackoff) * math.Pow(p.Multiplier, float64(attempt-1))
	if max := float64(p.MaxBackoff); base > max {
		base = max
	}
	if p.Jitter > 0 {
		// Symmetric jitter keeps the average delay unchanged.
		base *= 1 + p.Jitter*(2*random-1)
	}
	if base < 0 {
		return 0
	}
	return time.Duration(base)
}

// BreakerConfig degrades a failing CA for Cooldown after FailureThreshold
// consecutive failed issuance calls. A zero threshold disables the breaker.
type BreakerConfig struct {
	FailureThreshold int
	Cooldown         time.Duration
}

func (b BreakerConfig) withDefaults() BreakerConfig {
	if b.Cooldown <= 0 {
		b.Cooldown = 5 * time.Minute
	}
	return b
}

type breakerEntry struct {
	failures  int
	openUntil time.Time
	probing   bool
}

type breaker struct {
	cfg BreakerConfig
	now func() time.Time

	mu      sync.Mutex
	entries map[string]*breakerEntry
}

func newBreaker(cfg BreakerConfig, now func() time.Time) *breaker {
	return &breaker{cfg: cfg.withDefaults(), now: now, entries: make(map[string]*breakerEntry)}
}

// allow reports whether an attempt may start. After the cooldown it admits one
// half-open probe; concurrent callers wait until that probe finishes.
func (b *breaker) allow(ca string) bool {
	if b == nil || b.cfg.FailureThreshold <= 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.entries[ca]
	if entry == nil {
		return true
	}
	now := b.now()
	if entry.openUntil.IsZero() || !now.Before(entry.openUntil) {
		if entry.openUntil.IsZero() {
			return true
		}
		if entry.probing {
			return false
		}
		entry.probing = true
		return true
	}
	return false
}

// release ends a half-open probe without changing the failure count. Policy
// errors (for example an unauthorized identifier) do not indicate a CA outage,
// but they must still clear the probe flag so future requests are not blocked.
func (b *breaker) release(ca string) {
	if b == nil || b.cfg.FailureThreshold <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry := b.entries[ca]; entry != nil {
		entry.probing = false
	}
}

func (b *breaker) succeed(ca string) {
	if b == nil || b.cfg.FailureThreshold <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.entries, ca)
}

func (b *breaker) fail(ca string) {
	if b == nil || b.cfg.FailureThreshold <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.entries[ca]
	if entry == nil {
		entry = &breakerEntry{}
		b.entries[ca] = entry
	}
	entry.failures++
	entry.probing = false
	if entry.failures >= b.cfg.FailureThreshold {
		entry.openUntil = b.now().Add(b.cfg.Cooldown)
	}
}

// ACMEMetrics is the optional observability hook for retry and degradation.
type ACMEMetrics interface {
	ObserveACMEAttempt(ca, result string)
	ObserveACMFallback(from, to string)
}

type failoverRunner struct {
	policy  RetryPolicy
	breaker *breaker
	now     func() time.Time
	sleep   func(context.Context, time.Duration) error
	metrics ACMEMetrics
}

func newFailoverRunner(policy RetryPolicy, cfg BreakerConfig, now func() time.Time, metrics ACMEMetrics) *failoverRunner {
	if now == nil {
		now = time.Now
	}
	return &failoverRunner{
		policy:  policy.withDefaults(),
		breaker: newBreaker(cfg, now),
		now:     now,
		sleep:   sleepContext,
		metrics: metrics,
	}
}

// run tries candidates in order. Each CA gets its own retry budget for
// transient errors; a failed CA triggers a fallback to the next candidate.
func (r *failoverRunner) run(
	ctx context.Context,
	candidates []CAConfig,
	attempt func(context.Context, CAConfig) (*IssueResult, error),
) (*IssueResult, CAConfig, error) {
	var (
		errs   []error
		lastCA CAConfig
	)
	for i, ca := range candidates {
		lastCA = ca
		if !r.breaker.allow(ca.Name) {
			r.observeAttempt(ca.Name, "circuit_open")
			errs = append(errs, fmt.Errorf("%w: %s", ErrCAUnavailable, ca.Name))
			continue
		}
		var caErr error
		for n := 1; n <= r.policy.MaxAttempts; n++ {
			result, err := attempt(ctx, ca)
			if err == nil {
				r.breaker.succeed(ca.Name)
				r.observeAttempt(ca.Name, "success")
				return result, ca, nil
			}
			caErr = err
			retryable := isRetryable(err)
			if retryable {
				r.observeAttempt(ca.Name, "retryable_error")
			} else {
				r.observeAttempt(ca.Name, "permanent_error")
			}
			if ctx.Err() != nil {
				// Caller cancellation is not a CA fault; do not trip the
				// breaker or fall back to another channel.
				r.breaker.release(ca.Name)
				return nil, ca, err
			}
			if !retryable || n >= r.policy.MaxAttempts {
				break
			}
			// #nosec G404 -- randomness is used only for retry and sync jitter
			if err := r.sleep(ctx, r.policy.delay(n, rand.Float64())); err != nil {
				r.breaker.release(ca.Name)
				return nil, ca, err
			}
		}
		fallback := canFallback(caErr)
		if fallback {
			// Only CA-level failures count towards the circuit breaker.
			r.breaker.fail(ca.Name)
		} else {
			r.breaker.release(ca.Name)
		}
		errs = append(errs, fmt.Errorf("acme: ca %q: %w", ca.Name, caErr))
		if !fallback {
			break
		}
		if i+1 < len(candidates) && r.metrics != nil {
			r.metrics.ObserveACMFallback(ca.Name, candidates[i+1].Name)
		}
	}
	if len(errs) == 0 {
		return nil, lastCA, ErrNoCA
	}
	return nil, lastCA, errors.Join(errs...)
}

func (r *failoverRunner) observeAttempt(ca, result string) {
	if r.metrics != nil {
		r.metrics.ObserveACMEAttempt(ca, result)
	}
}

// isRetryable reports whether the same CA may succeed again. Rate limits and
// identifier/authorization problems are not retried; nonces, 5xx responses,
// and network faults are.
func isRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var rateLimited *legoacme.RateLimitedError
	if errors.As(err, &rateLimited) {
		return false
	}
	var problem *legoacme.ProblemDetails
	if errors.As(err, &problem) {
		switch problem.Type {
		case legoacme.BadNonceErr:
			return true
		case legoacme.RateLimitedErr, "urn:ietf:params:acme:error:rejectedIdentifier",
			"urn:ietf:params:acme:error:unauthorized",
			"urn:ietf:params:acme:error:malformed",
			"urn:ietf:params:acme:error:invalidContact",
			"urn:ietf:params:acme:error:userActionRequired":
			return false
		}
		if problem.HTTPStatus == http.StatusTooManyRequests {
			return false
		}
		return problem.HTTPStatus >= 500
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// canFallback reports whether switching to another CA could help. Bad
// identifiers or authorization failures are policy errors, not CA outages.
func canFallback(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var problem *legoacme.ProblemDetails
	if errors.As(err, &problem) {
		switch problem.Type {
		case "urn:ietf:params:acme:error:rejectedIdentifier",
			"urn:ietf:params:acme:error:unauthorized",
			"urn:ietf:params:acme:error:malformed",
			"urn:ietf:params:acme:error:invalidContact",
			"urn:ietf:params:acme:error:userActionRequired":
			return false
		}
	}
	return true
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
