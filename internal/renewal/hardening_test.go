package renewal

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

// certLookupErrorStore makes one certificate row unreadable while leaving the
// rest of the SQLite store intact. It models a partially restored or corrupted
// database without weakening production code paths for the test.
type certLookupErrorStore struct {
	*store.SQLiteStore
	certID string
	err    error
}

func (s *certLookupErrorStore) GetCertificate(ctx context.Context, id string) (*model.Certificate, error) {
	if id == s.certID {
		return nil, s.err
	}
	return s.SQLiteStore.GetCertificate(ctx, id)
}

// failedRenewalPersistStore rejects only the terminal failed-status update so
// the test can prove alerting does not depend on the failure row being written.
type failedRenewalPersistStore struct {
	*store.SQLiteStore
}

func (s *failedRenewalPersistStore) UpdateRenewal(ctx context.Context, r *model.Renewal) error {
	if r.Status == model.RenewalFailed {
		return errors.New("disk full")
	}
	return s.SQLiteStore.UpdateRenewal(ctx, r)
}

// TestFailureAlertSurvivesCertificateLookupError locks the failure-alert
// guarantee for the corrupt-database case: when the certificate row cannot be
// loaded, the scheduler still emits a renewal.failed alert keyed by the
// renewal's certificate ID instead of dropping the signal.
func TestFailureAlertSurvivesCertificateLookupError(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	notifier := &fakeAlerts{}
	s := newTestScheduler(t, f, &fakeIssuer{err: errors.New("CA unavailable")}, Options{Alerts: notifier})

	if err := s.Tick(ctx, f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	lookupErr := errors.New("corrupt certificate row")
	s.store = &certLookupErrorStore{SQLiteStore: f.store, certID: f.cert.ID, err: lookupErr}

	if err := s.ProcessDue(ctx, f.now); err == nil {
		t.Fatal("ProcessDue expected failure")
	}
	events := notifier.snapshot()
	if len(events) != 1 {
		t.Fatalf("alerts = %d, want 1", len(events))
	}
	got := events[0]
	if got.Type != alerts.EventRenewalFailed || got.CertificateID != f.cert.ID {
		t.Fatalf("alert = %+v, want renewal.failed for %s", got, f.cert.ID)
	}
	if got.Severity != "error" {
		t.Fatalf("severity = %q, want error when expiry is unknown", got.Severity)
	}
	if got.DaysLeft != nil || got.NotAfter != nil {
		t.Fatalf("expiry fields = days_left:%v not_after:%v, want omitted", got.DaysLeft, got.NotAfter)
	}
	if !strings.Contains(got.Error, lookupErr.Error()) {
		t.Fatalf("alert error = %q, want certificate lookup cause", got.Error)
	}
	if got := f.metrics.count(string(model.RenewalFailed)); got != 1 {
		t.Fatalf("failed metric = %d, want 1", got)
	}
}

// TestFailureAlertLookupErrorWithFailingChannelDoesNotPanic covers the
// combination of a missing certificate and a failing notification channel. The
// synthetic alert path must not dereference the nil certificate while logging
// the delivery error.
func TestFailureAlertLookupErrorWithFailingChannelDoesNotPanic(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	s := newTestScheduler(t, f, &fakeIssuer{err: errors.New("CA unavailable")}, Options{Alerts: failingAlerts{}})

	if err := s.Tick(ctx, f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	s.store = &certLookupErrorStore{SQLiteStore: f.store, certID: f.cert.ID, err: errors.New("corrupt certificate row")}
	if err := s.ProcessDue(ctx, f.now); err == nil {
		t.Fatal("ProcessDue expected failure")
	}
}

// TestFailureAlertSurvivesPersistError ensures a failed database write for the
// terminal renewal row cannot silence the failure alert or the metric.
func TestFailureAlertSurvivesPersistError(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, time.Now().UTC().Add(10*24*time.Hour))
	notifier := &fakeAlerts{}
	s := newTestScheduler(t, f, &fakeIssuer{err: errors.New("CA unavailable")}, Options{Alerts: notifier})

	if err := s.Tick(ctx, f.now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	s.store = &failedRenewalPersistStore{SQLiteStore: f.store}

	err := s.ProcessDue(ctx, f.now)
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("ProcessDue error = %v, want persisted failure error", err)
	}
	events := notifier.snapshot()
	if len(events) != 1 {
		t.Fatalf("alerts = %d, want 1", len(events))
	}
	got := events[0]
	if got.Type != alerts.EventRenewalFailed || got.CertificateID != f.cert.ID {
		t.Fatalf("alert = %+v, want renewal.failed for %s", got, f.cert.ID)
	}
	if !strings.Contains(got.Error, "persist failure") || !strings.Contains(got.Error, "disk full") {
		t.Fatalf("alert error = %q, want persistence cause", got.Error)
	}
	if got := f.metrics.count(string(model.RenewalFailed)); got != 1 {
		t.Fatalf("failed metric = %d, want 1", got)
	}
}
