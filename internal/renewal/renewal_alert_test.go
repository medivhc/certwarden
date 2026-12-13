package renewal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/model"
)

type failingAlerts struct{}

func (failingAlerts) Notify(context.Context, alerts.Event) error {
	return errors.New("webhook unavailable")
}

// TestFailedRenewalAlertSeverityFollowsRemainingDays covers the escalation
// contract used by operators: a failure with more than a week left is an
// error, while an imminent expiry becomes critical.
func TestFailedRenewalAlertSeverityFollowsRemainingDays(t *testing.T) {
	cases := []struct {
		days int
		want string
	}{
		{10, "error"},
		{7, "critical"},
		{2, "critical"},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("days_left=%d", tc.days), func(t *testing.T) {
			notAfter := time.Now().UTC().Truncate(time.Second).Add(time.Duration(tc.days) * 24 * time.Hour)
			f := newFixture(t, notAfter)
			notifier := &fakeAlerts{}
			s := newTestScheduler(t, f, &fakeIssuer{err: errors.New("CA unavailable")}, Options{Alerts: notifier})

			if err := s.Tick(context.Background(), f.now); err != nil {
				t.Fatalf("Tick: %v", err)
			}
			if err := s.ProcessDue(context.Background(), f.now); err == nil {
				t.Fatal("ProcessDue expected failure")
			}
			events := notifier.snapshot()
			if len(events) != 1 {
				t.Fatalf("alerts = %d, want 1", len(events))
			}
			got := events[0]
			if got.Type != alerts.EventRenewalFailed || got.Severity != tc.want {
				t.Fatalf("alert = %+v, want severity %q", got, tc.want)
			}
			if got.DaysLeft == nil || *got.DaysLeft < 1 || *got.DaysLeft > tc.days {
				t.Fatalf("days_left = %v, want 1..%d", got.DaysLeft, tc.days)
			}
			if got.NotAfter == nil || !got.NotAfter.Equal(notAfter) {
				t.Fatalf("not_after = %v, want %v", got.NotAfter, notAfter)
			}
			if f.metrics.count(string(model.RenewalFailed)) != 1 {
				t.Fatalf("failed metric = %d, want 1", f.metrics.count(string(model.RenewalFailed)))
			}
		})
	}
}

// TestFailedRenewalSeverityRoundsUpPartialDays locks the documented boundary:
// a certificate with 7d12h left is still an error (not yet "<=7d"), while one
// with 6d23h left is critical. A floor-based calculation upgraded the former
// too early and disagreed with the webhook ladder.
func TestFailedRenewalSeverityRoundsUpPartialDays(t *testing.T) {
	cases := []struct {
		name      string
		remaining time.Duration
		want      string
		wantDays  int
	}{
		{"just over seven days", 7*24*time.Hour + 12*time.Hour, "error", 8},
		{"just under seven days", 7*24*time.Hour - time.Hour, "critical", 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			notAfter := time.Now().UTC().Truncate(time.Second).Add(tc.remaining)
			f := newFixture(t, notAfter)
			notifier := &fakeAlerts{}
			s := newTestScheduler(t, f, &fakeIssuer{err: errors.New("CA unavailable")}, Options{Alerts: notifier})

			if err := s.Tick(context.Background(), f.now); err != nil {
				t.Fatalf("Tick: %v", err)
			}
			if err := s.ProcessDue(context.Background(), f.now); err == nil {
				t.Fatal("ProcessDue expected failure")
			}
			events := notifier.snapshot()
			if len(events) != 1 {
				t.Fatalf("alerts = %d, want 1", len(events))
			}
			got := events[0]
			if got.Severity != tc.want {
				t.Fatalf("severity = %q, want %q (days_left=%v)", got.Severity, tc.want, got.DaysLeft)
			}
			if got.DaysLeft == nil || *got.DaysLeft != tc.wantDays {
				t.Fatalf("days_left = %v, want %d", got.DaysLeft, tc.wantDays)
			}
		})
	}
}

// TestAlertDeliveryFailureDoesNotMaskRenewalFailure ensures a broken webhook
// cannot change renewal semantics: the renewal is still failed, metered, and
// retried.
func TestAlertDeliveryFailureDoesNotMaskRenewalFailure(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	s := newTestScheduler(t, f, &fakeIssuer{err: errors.New("CA unavailable")}, Options{Alerts: failingAlerts{}})

	if err := s.Tick(context.Background(), f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	err := s.ProcessDue(context.Background(), f.now)
	if err == nil {
		t.Fatal("ProcessDue expected failure")
	}
	if got := err.Error(); !strings.Contains(got, "CA unavailable") {
		t.Fatalf("ProcessDue error = %q, want the issuer cause", got)
	}
	history, err := f.store.ListRenewals(context.Background(), f.cert.ID)
	if err != nil {
		t.Fatalf("ListRenewals: %v", err)
	}
	var failed, retry bool
	for _, r := range history {
		switch r.Status {
		case model.RenewalFailed:
			failed = true
		case model.RenewalScheduled:
			retry = true
		}
	}
	if !failed || !retry {
		t.Fatalf("renewals = %+v, want failed + retry", history)
	}
	if f.metrics.count(string(model.RenewalFailed)) != 1 {
		t.Fatalf("failed metric = %d, want 1", f.metrics.count(string(model.RenewalFailed)))
	}
}
