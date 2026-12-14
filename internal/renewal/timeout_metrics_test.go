package renewal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
)

// timeoutError implements net.Error so the scheduler can classify a client
// timeout without depending on the exact error text.
type timeoutError struct{}

func (timeoutError) Error() string   { return "acme: request canceled (Client.Timeout exceeded)" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

type renewalDuration struct {
	result string
	took   time.Duration
}

type durationMetrics struct {
	*fakeMetrics
	mu        sync.Mutex
	durations []renewalDuration
}

func (m *durationMetrics) ObserveRenewalDuration(result string, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.durations = append(m.durations, renewalDuration{result: result, took: d})
}

func (m *durationMetrics) durationsFor(result string) []time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []time.Duration
	for _, got := range m.durations {
		if got.result == result {
			out = append(out, got.took)
		}
	}
	return out
}

func newDurationScheduler(t *testing.T, f *fixture, issuer acme.Issuer, metrics *durationMetrics) *Scheduler {
	t.Helper()
	return NewSchedulerWithOptions(f.store, issuer, Options{
		Before:       30 * 24 * time.Hour,
		Saver:        f.repo,
		Metrics:      metrics,
		Now:          func() time.Time { return f.now },
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		RetryBackoff: []time.Duration{15 * time.Minute, time.Hour},
	})
}

func scheduleDue(t *testing.T, s *Scheduler, f *fixture) {
	t.Helper()
	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := s.ProcessDue(context.Background(), f.now); err == nil {
		t.Fatal("ProcessDue expected failure")
	}
}

// TestRenewalTimeoutIsClassifiedAndTimed keeps client timeouts distinct from
// ordinary CA failures so capacity alerts can target slow issuance.
func TestRenewalTimeoutIsClassifiedAndTimed(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	metrics := &durationMetrics{fakeMetrics: &fakeMetrics{}}
	s := newDurationScheduler(t, f, &fakeIssuer{err: timeoutError{}}, metrics)

	scheduleDue(t, s, f)

	if got := metrics.count("timeout"); got != 1 {
		t.Fatalf("timeout metric = %d, want 1", got)
	}
	if got := metrics.count("failed"); got != 0 {
		t.Fatalf("failed metric = %d, want 0 for a timeout", got)
	}
	took := metrics.durationsFor("timeout")
	if len(took) != 1 || took[0] < 0 {
		t.Fatalf("timeout durations = %v, want one non-negative sample", took)
	}
}

// TestRenewalDeadlineExceededIsTimeout covers issuers that wrap the context
// error instead of returning a net.Error.
func TestRenewalDeadlineExceededIsTimeout(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	metrics := &durationMetrics{fakeMetrics: &fakeMetrics{}}
	issuer := &fakeIssuer{err: fmt.Errorf("issue: %w", context.DeadlineExceeded)}
	s := newDurationScheduler(t, f, issuer, metrics)

	scheduleDue(t, s, f)

	if got := metrics.count("timeout"); got != 1 {
		t.Fatalf("timeout metric = %d, want 1", got)
	}
	if got := metrics.count("failed"); got != 0 {
		t.Fatalf("failed metric = %d, want 0", got)
	}
	if got := metrics.durationsFor("timeout"); len(got) != 1 {
		t.Fatalf("timeout durations = %v, want one sample", got)
	}
}

// TestRenewalSuccessRecordsDuration keeps the duration gauge populated for the
// healthy path as well, so /metrics always has a recent sample.
func TestRenewalSuccessRecordsDuration(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	metrics := &durationMetrics{fakeMetrics: &fakeMetrics{}}
	issuer := &fakeIssuer{issueFn: func(req acme.IssueRequest) (*acme.IssueResult, error) {
		return issueResult(t, req.Names, f.now.Add(-time.Hour), f.now.Add(90*24*time.Hour)), nil
	}}
	s := newDurationScheduler(t, f, issuer, metrics)

	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := s.ProcessDue(context.Background(), f.now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if got := metrics.count("succeeded"); got != 1 {
		t.Fatalf("succeeded metric = %d, want 1", got)
	}
	if got := metrics.durationsFor("succeeded"); len(got) != 1 || got[0] < 0 {
		t.Fatalf("succeeded durations = %v, want one non-negative sample", got)
	}
}

// TestRenewalOutcomeIgnoresShutdown keeps a cancelled serve process out of the
// timeout/failure counters; interruption is not a certificate failure.
func TestRenewalOutcomeIgnoresShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := renewalOutcome(ctx, context.Canceled); got != "" {
		t.Fatalf("cancelled outcome = %q, want empty", got)
	}
	if got := renewalOutcome(context.Background(), timeoutError{}); got != "timeout" {
		t.Fatalf("timeout outcome = %q", got)
	}
	if got := renewalOutcome(context.Background(), errors.New("ca unavailable")); got != "failed" {
		t.Fatalf("failure outcome = %q", got)
	}
	if got := renewalOutcome(context.Background(), nil); got != "succeeded" {
		t.Fatalf("success outcome = %q", got)
	}
}
