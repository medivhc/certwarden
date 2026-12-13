package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/dashboard"
	"github.com/medivhc/certwarden/internal/distribution"
	"github.com/medivhc/certwarden/internal/inventory"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/renewal"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/telemetry"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// regressionSink is a real HTTP receiver for the post-merge regression
// scenarios. It records decoded certwarden.alert/v1 documents so assertions
// cover what leaves the process, not just the lifecycle's in-memory state.
type regressionSink struct {
	mu     sync.Mutex
	events []alerts.Event
}

func (s *regressionSink) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event alerts.Event
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.events = append(s.events, event)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
}

func (s *regressionSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

func (s *regressionSink) snapshot() []alerts.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]alerts.Event(nil), s.events...)
}

func waitForRegressionEvents(t *testing.T, sink *regressionSink, want int) []alerts.Event {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sink.count() >= want {
			return sink.snapshot()
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("webhook events = %d, want %d; got %+v", sink.count(), want, sink.snapshot())
	return nil
}

// newRegressionLifecycle wires the production lifecycle to real SQLite and a
// real HTTP webhook. It returns the fixed clock used by the caller.
func newRegressionLifecycle(t *testing.T, st *store.SQLiteStore, sink *regressionSink, now time.Time) *alerts.Lifecycle {
	t.Helper()
	server := httptest.NewServer(sink.handler())
	t.Cleanup(server.Close)
	webhook, err := alerts.NewWebhook(alerts.Config{
		URL:        server.URL,
		Timeout:    2 * time.Second,
		MaxRetries: 1,
		QueueSize:  16,
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	t.Cleanup(func() { _ = webhook.Close(context.Background()) })
	lifecycle, err := alerts.NewLifecycle(st, webhook, alerts.LifecycleConfig{
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLifecycle: %v", err)
	}
	return lifecycle
}

func seedRegressionCertificate(t *testing.T, f *fixture, domain string, notAfter time.Time) *model.Certificate {
	t.Helper()
	result, err := newIssueResult([]string{domain}, f.now.Add(-time.Hour), notAfter)
	if err != nil {
		t.Fatalf("issue result: %v", err)
	}
	cert, err := f.repo.SaveIssued(context.Background(), result, certrepo.IssueMeta{
		PrimaryDomain: domain,
		Names:         []string{domain},
		KeyType:       protocol.KeyTypeECDSAP256,
	})
	if err != nil {
		t.Fatalf("SaveIssued(%s): %v", domain, err)
	}
	return cert
}

func regressionMetric(t *testing.T, text, sample string) float64 {
	t.Helper()
	prefix := sample + " "
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			value, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(line, prefix)), 64)
			if err != nil {
				t.Fatalf("parse metric %q: %v", line, err)
			}
			return value
		}
	}
	t.Fatalf("metric %q not found in:\n%s", sample, text)
	return 0
}

// TestPostMergeDashboardTelemetryLifecycleReconcile covers the p42 dashboard /
// telemetry reconciliation after a p45-style revocation: the dashboard summary
// and the gauges share one state projection, the revoked certificate leaves the
// expiry family, and an acknowledged alert record in the same SQLite database
// survives both refreshes.
func TestPostMergeDashboardTelemetryLifecycleReconcile(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := f.now

	critical := seedRegressionCertificate(t, f, "critical.example.com", now.Add(6*24*time.Hour))
	seedRegressionCertificate(t, f, "ok.example.com", now.Add(100*24*time.Hour))
	expired := seedRegressionCertificate(t, f, "expired.example.com", now.Add(80*24*time.Hour))
	revoked := seedRegressionCertificate(t, f, "revoked.example.com", now.Add(90*24*time.Hour))
	if err := f.store.SetCertificateStatus(ctx, expired.ID, model.CertificateExpired, nil); err != nil {
		t.Fatalf("SetCertificateStatus(expired): %v", err)
	}
	if err := f.store.SetCertificateStatus(ctx, revoked.ID, model.CertificateRevoked, &now); err != nil {
		t.Fatalf("SetCertificateStatus(revoked): %v", err)
	}

	svc := dashboard.NewService(f.store)
	svc.SetClock(func() time.Time { return now })
	snapshot, err := svc.Build(ctx, now)
	if err != nil {
		t.Fatalf("dashboard.Build: %v", err)
	}
	if snapshot.Summary.Total != 5 || snapshot.Summary.OK != 1 ||
		snapshot.Summary.Warning != 1 || snapshot.Summary.Critical != 1 ||
		snapshot.Summary.Expired != 1 || snapshot.Summary.Revoked != 1 {
		t.Fatalf("dashboard summary = %+v, want 1/1/1/1/1 of 5", snapshot.Summary)
	}

	metrics := telemetry.NewMetrics()
	summary, err := inventory.Refresh(ctx, f.store, metrics, now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("inventory.Refresh: %v", err)
	}
	if summary.Total != 5 || summary.States[dashboard.StateCritical] != 1 ||
		summary.States[dashboard.StateWarning] != 1 || summary.States[dashboard.StateRevoked] != 1 {
		t.Fatalf("inventory summary = %+v", summary)
	}
	render := metrics.Render()
	for state, want := range map[string]int{
		dashboard.StateOK:       1,
		dashboard.StateWarning:  1,
		dashboard.StateCritical: 1,
		dashboard.StateExpired:  1,
		dashboard.StateRevoked:  1,
	} {
		sample := `certwarden_dashboard_certificates_total{state="` + state + `"}`
		if got := regressionMetric(t, render, sample); got != float64(want) {
			t.Fatalf("%s = %v, want %d", sample, got, want)
		}
	}
	if got := regressionMetric(t, render, `certwarden_certificate_expiry_seconds{domain="critical.example.com"}`); got < 6*24*3600-1 || got > 6*24*3600+1 {
		t.Fatalf("critical expiry = %v, want ~518400", got)
	}
	if _, found := summary.Expiries["revoked.example.com"]; found {
		t.Fatalf("revoked certificate leaked into expiry series: %+v", summary.Expiries)
	}

	sink := &regressionSink{}
	lifecycle := newRegressionLifecycle(t, f.store, sink, now)
	days := 6
	notAfter := critical.NotAfter
	event := alerts.Event{
		Type:          alerts.EventExpiryWarning,
		Severity:      alerts.SeverityCritical,
		Title:         "certificate expiring: critical.example.com",
		Message:       "certificate critical.example.com matched expiring-7d",
		CertificateID: critical.ID,
		PrimaryDomain: critical.PrimaryDomain,
		Rule:          "expiring-7d",
		DaysLeft:      &days,
		NotAfter:      &notAfter,
	}
	if err := lifecycle.Notify(ctx, event); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	payloads := waitForRegressionEvents(t, sink, 1)
	if payloads[0].Type != alerts.EventExpiryWarning || payloads[0].CertificateID != critical.ID {
		t.Fatalf("delivered event = %+v", payloads[0])
	}
	key := alerts.AlertKey(event)
	if changed, err := lifecycle.Acknowledge(ctx, alerts.Match{Key: key}, "oncall", "P46-1"); err != nil || changed != 1 {
		t.Fatalf("Acknowledge = %d, %v", changed, err)
	}

	// The same certificate is revoked between two inventory refreshes. The
	// dashboard and gauges must both move critical -> revoked, the expiry series
	// must disappear, and the operator acknowledgement must remain durable.
	if err := f.store.SetCertificateStatus(ctx, critical.ID, model.CertificateRevoked, &now); err != nil {
		t.Fatalf("revoke critical: %v", err)
	}
	snapshot, err = svc.Build(ctx, now)
	if err != nil {
		t.Fatalf("dashboard.Build after revoke: %v", err)
	}
	if snapshot.Summary.Critical != 0 || snapshot.Summary.Revoked != 2 {
		t.Fatalf("summary after revoke = %+v, want critical=0 revoked=2", snapshot.Summary)
	}
	summary, err = inventory.Refresh(ctx, f.store, metrics, now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("inventory.Refresh after revoke: %v", err)
	}
	if summary.States[dashboard.StateCritical] != 0 || summary.States[dashboard.StateRevoked] != 2 {
		t.Fatalf("inventory after revoke = %+v", summary.States)
	}
	render = metrics.Render()
	if strings.Contains(render, `domain="critical.example.com"`) {
		t.Fatalf("revoked expiry series still present:\n%s", render)
	}
	record, err := f.store.GetAlert(ctx, key)
	if err != nil {
		t.Fatalf("GetAlert after refresh: %v", err)
	}
	if record.Status != alerts.StatusAcknowledged || record.AckNote != "P46-1" {
		t.Fatalf("alert after refresh = %+v, want acknowledged P46-1", record)
	}
}

// TestPostMergeForgedAgentHintKeepsDashboardOnServerExpiry covers the p45
// security hardening against the p42 dashboard: a forged days_left hint can
// trigger at most one renewal inside the cooldown, and both the page and the
// expiry gauge continue to use the certificate's real 20-day remainder. The
// failure alert for that certificate is acknowledged through the real lifecycle
// and remains acknowledged after the next inventory refresh.
func TestPostMergeForgedAgentHintKeepsDashboardOnServerExpiry(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()
	client, _, enrolled := enrollAgent(t, env, "p46-renew-node", []string{"*.example.com"})
	client.SetRetryPolicy(0, time.Millisecond, time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	now := env.fixture.now
	cert := seedDistributionCertificate(t, env, []string{"renew.example.com"}, now.Add(20*24*time.Hour))
	if _, err := env.dist.RequestRenewal(ctx, enrolled.AgentID, cert.ID, "agent", 1); err != nil {
		t.Fatalf("first RequestRenewal: %v", err)
	}
	failActiveRenewal(t, env, cert.ID)
	if _, err := env.dist.RequestRenewal(ctx, enrolled.AgentID, cert.ID, "agent", 1); !errors.Is(err, distribution.ErrRateLimited) {
		t.Fatalf("second RequestRenewal = %v, want ErrRateLimited", err)
	}
	if err := client.RequestRenewal(ctx, cert.ID, 1); err == nil {
		t.Fatal("HTTP RequestRenewal succeeded, want 429")
	}

	svc := dashboard.NewService(env.fixture.store)
	svc.SetClock(func() time.Time { return now })
	snapshot, err := svc.Build(ctx, now)
	if err != nil {
		t.Fatalf("dashboard.Build: %v", err)
	}
	var row *protocol.CertRow
	for i := range snapshot.Certificates {
		if snapshot.Certificates[i].ID == cert.ID {
			row = &snapshot.Certificates[i]
			break
		}
	}
	if row == nil {
		t.Fatalf("certificate %s missing from dashboard", cert.ID)
	}
	if row.State != dashboard.StateWarning || row.DaysLeft < 19 || row.DaysLeft > 20 {
		t.Fatalf("dashboard row = %+v, want warning with 19-20 days", row)
	}
	if snapshot.Summary.Critical != 0 {
		t.Fatalf("forged days_left downgraded dashboard to critical: %+v", snapshot.Summary)
	}

	metrics := telemetry.NewMetrics()
	summary, err := inventory.Refresh(ctx, env.fixture.store, metrics, now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("inventory.Refresh: %v", err)
	}
	if got := regressionMetric(t, metrics.Render(),
		`certwarden_certificate_expiry_seconds{domain="renew.example.com"}`); got < 20*24*3600-2 || got > 20*24*3600+1 {
		t.Fatalf("expiry gauge = %v, want ~1728000", got)
	}
	if summary.States[dashboard.StateWarning] < 1 || summary.States[dashboard.StateCritical] != 0 {
		t.Fatalf("inventory states = %+v", summary.States)
	}

	sink := &regressionSink{}
	lifecycle := newRegressionLifecycle(t, env.fixture.store, sink, now)
	failure := alerts.Event{
		Type:          alerts.EventRenewalFailed,
		Severity:      "error",
		Title:         "certwarden renewal failed: renew.example.com",
		Message:       "renewal failed after a forged agent hint",
		CertificateID: cert.ID,
		PrimaryDomain: cert.PrimaryDomain,
		RenewalID:     "ren_p46",
		Error:         "CA unavailable",
	}
	if err := lifecycle.Notify(ctx, failure); err != nil {
		t.Fatalf("Notify renewal.failed: %v", err)
	}
	payloads := waitForRegressionEvents(t, sink, 1)
	if payloads[0].Type != alerts.EventRenewalFailed || payloads[0].CertificateID != cert.ID {
		t.Fatalf("delivered failure = %+v", payloads[0])
	}
	key := alerts.AlertKey(failure)
	if changed, err := lifecycle.Acknowledge(ctx, alerts.Match{Key: key}, "oncall", "P46-2"); err != nil || changed != 1 {
		t.Fatalf("Acknowledge = %d, %v", changed, err)
	}
	if _, err := inventory.Refresh(ctx, env.fixture.store, metrics, now, dashboard.Thresholds{}); err != nil {
		t.Fatalf("inventory.Refresh after ack: %v", err)
	}
	record, err := env.fixture.store.GetAlert(ctx, key)
	if err != nil {
		t.Fatalf("GetAlert: %v", err)
	}
	if record.Status != alerts.StatusAcknowledged || record.AckNote != "P46-2" {
		t.Fatalf("alert after refresh = %+v, want acknowledged P46-2", record)
	}
}

// TestPostMergeRenewalFailureAlertReachesDashboard drives the real renewal
// scheduler, SQLite store, lifecycle and HTTP webhook together: a CA failure
// becomes a renewal.failed alert, the renewal metric increments, the dashboard
// still reports the certificate's server-derived warning state, and the
// acknowledgement survives a telemetry refresh.
func TestPostMergeRenewalFailureAlertReachesDashboard(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	now := f.now

	sink := &regressionSink{}
	lifecycle := newRegressionLifecycle(t, f.store, sink, now)
	metrics := telemetry.NewMetrics()
	scheduler := renewal.NewSchedulerWithOptions(f.store, &fakeIssuer{err: errors.New("CA unavailable")}, renewal.Options{
		Before:  30 * 24 * time.Hour,
		Saver:   f.repo,
		Metrics: metrics,
		Alerts:  lifecycle,
		Now:     func() time.Time { return now },
	})
	if err := scheduler.Tick(ctx, now); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if err := scheduler.ProcessDue(ctx, now); err == nil {
		t.Fatal("ProcessDue expected CA failure")
	}

	payloads := waitForRegressionEvents(t, sink, 1)
	got := payloads[0]
	if got.Type != alerts.EventRenewalFailed || got.CertificateID != f.cert.ID {
		t.Fatalf("delivered failure = %+v, want renewal.failed for %s", got, f.cert.ID)
	}
	if !strings.Contains(got.Error, "CA unavailable") {
		t.Fatalf("failure error = %q, want CA cause", got.Error)
	}
	if got := regressionMetric(t, metrics.Render(), `certwarden_renewals_total{result="failed"}`); got != 1 {
		t.Fatalf("failed renewal metric = %v, want 1", got)
	}

	svc := dashboard.NewService(f.store)
	svc.SetClock(func() time.Time { return now })
	snapshot, err := svc.Build(ctx, now)
	if err != nil {
		t.Fatalf("dashboard.Build: %v", err)
	}
	if snapshot.Summary.Warning != 1 || snapshot.Summary.Critical != 0 {
		t.Fatalf("dashboard summary after failure = %+v, want warning=1 critical=0", snapshot.Summary)
	}
	summary, err := inventory.Refresh(ctx, f.store, metrics, now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("inventory.Refresh: %v", err)
	}
	if summary.States[dashboard.StateWarning] != 1 || summary.States[dashboard.StateCritical] != 0 {
		t.Fatalf("inventory states after failure = %+v", summary.States)
	}
	if got := regressionMetric(t, metrics.Render(),
		`certwarden_certificate_expiry_seconds{domain="example.com"}`); got < 9*24*3600 || got > 11*24*3600 {
		t.Fatalf("expiry gauge after failure = %v, want ~10d", got)
	}

	key := alerts.AlertKey(got)
	if changed, err := lifecycle.Acknowledge(ctx, alerts.Match{Key: key}, "oncall", "P46-3"); err != nil || changed != 1 {
		t.Fatalf("Acknowledge = %d, %v", changed, err)
	}
	if _, err := inventory.Refresh(ctx, f.store, metrics, now, dashboard.Thresholds{}); err != nil {
		t.Fatalf("inventory.Refresh after ack: %v", err)
	}
	record, err := f.store.GetAlert(ctx, key)
	if err != nil {
		t.Fatalf("GetAlert: %v", err)
	}
	if record.Status != alerts.StatusAcknowledged || record.AckNote != "P46-3" {
		t.Fatalf("alert after refresh = %+v, want acknowledged P46-3", record)
	}
}
