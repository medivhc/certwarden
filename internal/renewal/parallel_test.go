package renewal

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/model"
)

// gateIssuer blocks every issuance until release is closed and records how
// many calls the scheduler has in flight at once.
type gateIssuer struct {
	entered  chan struct{}
	release  chan struct{}
	inFlight atomic.Int64
	max      atomic.Int64
}

func (g *gateIssuer) Issue(ctx context.Context, req acme.IssueRequest) (*acme.IssueResult, error) {
	cur := g.inFlight.Add(1)
	defer g.inFlight.Add(-1)
	for {
		peak := g.max.Load()
		if cur <= peak || g.max.CompareAndSwap(peak, cur) {
			break
		}
	}
	select {
	case g.entered <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case <-g.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	now := time.Now().UTC()
	return benchIssueResultAt(req.Names, now.Add(-time.Hour), now.Add(90*24*time.Hour))
}

func (g *gateIssuer) Revoke(context.Context, *model.Certificate, acme.RevocationReason) error {
	return nil
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestProcessDueUsesBoundedWorkerPool proves that a batch of due renewals is
// executed in parallel up to the configured limit and never above it.
func TestProcessDueUsesBoundedWorkerPool(t *testing.T) {
	const (
		certs   = 6
		workers = 3
	)
	st, repo, ids := newRenewalRepo(t, certs)
	issuer := &gateIssuer{entered: make(chan struct{}, certs), release: make(chan struct{})}
	s := NewSchedulerWithOptions(st, issuer, Options{
		Saver:       repo,
		Concurrency: workers,
		Logger:      testLogger(),
	})

	ctx := context.Background()
	now := time.Now().UTC()
	for _, id := range ids {
		if _, err := s.Schedule(ctx, id, model.RenewalTriggerScheduler, now.Add(-time.Minute)); err != nil {
			t.Fatalf("Schedule %s: %v", id, err)
		}
	}

	done := make(chan error, 1)
	go func() { done <- s.ProcessDue(ctx, now) }()

	for i := 0; i < workers; i++ {
		select {
		case <-issuer.entered:
		case <-time.After(10 * time.Second):
			t.Fatalf("only %d renewal(s) reached the issuer, want %d", i, workers)
		}
	}
	if got := issuer.inFlight.Load(); got != workers {
		t.Fatalf("in-flight renewals = %d, want %d", got, workers)
	}
	close(issuer.release)
	if err := <-done; err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if got := issuer.max.Load(); got != workers {
		t.Fatalf("peak in-flight renewals = %d, want %d", got, workers)
	}

	for _, id := range ids {
		history, err := st.ListRenewals(ctx, id)
		if err != nil {
			t.Fatalf("ListRenewals %s: %v", id, err)
		}
		if len(history) != 1 || history[0].Status != model.RenewalSucceeded {
			t.Fatalf("renewal history for %s = %+v, want one succeeded row", id, history)
		}
	}
}

// TestProcessDueConcurrencyOneIsSerial keeps the historical single-threaded
// behaviour available for constrained deployments.
func TestProcessDueConcurrencyOneIsSerial(t *testing.T) {
	const certs = 3
	st, repo, ids := newRenewalRepo(t, certs)
	issuer := &gateIssuer{entered: make(chan struct{}, certs), release: make(chan struct{})}
	close(issuer.release)
	s := NewSchedulerWithOptions(st, issuer, Options{
		Saver:       repo,
		Concurrency: 1,
		Logger:      testLogger(),
	})

	ctx := context.Background()
	now := time.Now().UTC()
	for _, id := range ids {
		if _, err := s.Schedule(ctx, id, model.RenewalTriggerScheduler, now.Add(-time.Minute)); err != nil {
			t.Fatalf("Schedule %s: %v", id, err)
		}
	}
	if err := s.ProcessDue(ctx, now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if got := issuer.max.Load(); got != 1 {
		t.Fatalf("peak in-flight renewals = %d, want 1", got)
	}
}

func TestSchedulerConcurrencyDefaultsAndClamp(t *testing.T) {
	cases := []struct {
		name string
		in   int
		want int
	}{
		{"default", 0, defaultConcurrency},
		{"negative", -3, defaultConcurrency},
		{"explicit", 4, 4},
		{"clamped", maxConcurrency + 1, maxConcurrency},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewSchedulerWithOptions(nil, nil, Options{Concurrency: tc.in})
			if s.concurrency != tc.want {
				t.Fatalf("concurrency = %d, want %d", s.concurrency, tc.want)
			}
		})
	}
}
