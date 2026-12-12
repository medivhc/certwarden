package renewal

import (
	"context"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/model"
)

// These tests pin the "no false alarm" contract for the multi-CA path: a
// successful issuance stays silent even when the result came from a fallback
// CA, and a freshly renewed certificate must not immediately trip an expiry
// warning for its old version.

func TestFallbackRenewalSuccessDoesNotAlert(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	issuer := &fakeIssuer{}
	issuer.issueFn = func(req acme.IssueRequest) (*acme.IssueResult, error) {
		result := issueResult(t, req.Names, f.now.Add(-time.Hour), f.now.Add(90*24*time.Hour))
		// The real issuer records the CA that actually produced the result.
		// A fallback success is still a success and must not look degraded.
		result.CAName = "internal-backup"
		result.AccountID = "acct_backup"
		return result, nil
	}
	notifier := &fakeAlerts{}
	s := newTestScheduler(t, f, issuer, Options{
		Alerts:     notifier,
		AlertRules: alerts.DefaultRules(),
	})

	ctx := context.Background()
	if err := s.Tick(ctx, f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := s.ProcessDue(ctx, f.now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if events := notifier.snapshot(); len(events) != 0 {
		t.Fatalf("fallback success emitted alerts: %+v", events)
	}

	history, err := f.store.ListRenewals(ctx, f.cert.ID)
	if err != nil {
		t.Fatalf("ListRenewals: %v", err)
	}
	if len(history) != 1 || history[0].Status != model.RenewalSucceeded {
		t.Fatalf("renewal history = %+v, want one succeeded renewal", history)
	}

	// The replacement is valid for 90 days, so the expiry ladder must stay
	// quiet even though the previous version was inside the 30-day window.
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("ExpiryTick: %v", err)
	}
	if events := notifier.snapshot(); len(events) != 0 {
		t.Fatalf("renewed certificate emitted expiry alerts: %+v", events)
	}
}

func TestSuccessfulRenewalClearsPendingExpiryTier(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(13*24*time.Hour))
	issuer := &fakeIssuer{}
	issuer.issueFn = func(req acme.IssueRequest) (*acme.IssueResult, error) {
		return issueResult(t, req.Names, f.now.Add(-time.Hour), f.now.Add(90*24*time.Hour)), nil
	}
	notifier := &fakeAlerts{}
	s := newTestScheduler(t, f, issuer, Options{
		Alerts:     notifier,
		AlertRules: alerts.DefaultRules(),
	})

	ctx := context.Background()
	// The initial certificate is 13 days out, i.e. inside the warning tier.
	// Renew it before any expiry scan so operators never receive a stale
	// warning for a certificate that has already been replaced.
	if err := s.Tick(ctx, f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := s.ProcessDue(ctx, f.now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if err := s.ExpiryTick(ctx, f.now); err != nil {
		t.Fatalf("ExpiryTick: %v", err)
	}
	if events := notifier.snapshot(); len(events) != 0 {
		t.Fatalf("alerts after renewal = %+v, want none", events)
	}
	if len(s.expirySent) != 0 {
		t.Fatalf("expirySent = %+v, want empty after renewal", s.expirySent)
	}
}
