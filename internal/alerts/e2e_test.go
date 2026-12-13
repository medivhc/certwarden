package alerts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/store"
)

// webhookSink is a real HTTP receiver used by the lifecycle end-to-end test.
// It records decoded certwarden.alert/v1 payloads so assertions cover the
// bytes that leave the process, not just the in-memory event.
type webhookSink struct {
	mu       sync.Mutex
	payloads []alerts.Event
	headers  []http.Header
}

func (s *webhookSink) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event alerts.Event
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.payloads = append(s.payloads, event)
		s.headers = append(s.headers, r.Header.Clone())
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
}

func (s *webhookSink) snapshot() []alerts.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]alerts.Event(nil), s.payloads...)
}

func (s *webhookSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.payloads)
}

func waitForPayloads(t *testing.T, sink *webhookSink, want int) []alerts.Event {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sink.count() >= want {
			return sink.snapshot()
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("webhook payloads = %d, want %d; got %+v", sink.count(), want, sink.snapshot())
	return nil
}

// TestLifecycleEndToEnd drives the production lifecycle stack: SQLite state,
// template rendering, webhook delivery over HTTP, acknowledgement, silence,
// severity escalation, recovery notifications, renewal recovery, and the
// repeat/prune tick. It is the alert-lifecycle acceptance gate referenced by
// RELEASE-CHECKLIST.md and docs/E2E-ACCEPTANCE.md.
func TestLifecycleEndToEnd(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	sink := &webhookSink{}
	server := httptest.NewServer(sink.handler())
	t.Cleanup(server.Close)

	webhook, err := alerts.NewWebhook(alerts.Config{
		URL:        server.URL,
		Timeout:    2 * time.Second,
		MaxRetries: 1,
		QueueSize:  32,
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	t.Cleanup(func() { _ = webhook.Close(context.Background()) })

	templates, err := alerts.ParseTemplates("[{{.Severity}}] {{.Title}}", "{{.Message}} rule={{.Rule}} days={{.DaysLeft}}")
	if err != nil {
		t.Fatalf("ParseTemplates: %v", err)
	}
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	lifecycle, err := alerts.NewLifecycle(st, webhook, alerts.LifecycleConfig{
		DedupInterval:  20 * time.Minute,
		RepeatInterval: 30 * time.Minute,
		Retention:      24 * time.Hour,
		Templates:      templates,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLifecycle: %v", err)
	}
	advance := func(d time.Duration) { now = now.Add(d) }
	days := 20
	notAfter := now.Add(20 * 24 * time.Hour)
	expiry := alerts.Event{
		Type:          alerts.EventExpiryWarning,
		Severity:      alerts.SeverityInfo,
		Title:         "certificate expiring: e2e.example",
		Message:       "certificate e2e.example matched expiring-30d",
		CertificateID: "cert_e2e",
		PrimaryDomain: "e2e.example",
		Rule:          "expiring-30d",
		DaysLeft:      &days,
		NotAfter:      &notAfter,
	}

	// 1. Firing notification is rendered and delivered over HTTP.
	if err := lifecycle.Notify(ctx, expiry); err != nil {
		t.Fatalf("Notify firing: %v", err)
	}
	payloads := waitForPayloads(t, sink, 1)
	if got := payloads[0]; got.Schema != alerts.Schema || got.Type != alerts.EventExpiryWarning {
		t.Fatalf("first payload = %+v", got)
	}
	if payloads[0].Title != "[info] certificate expiring: e2e.example" {
		t.Fatalf("templated title = %q", payloads[0].Title)
	}
	if payloads[0].Message != "certificate e2e.example matched expiring-30d rule=expiring-30d days=20" {
		t.Fatalf("templated message = %q", payloads[0].Message)
	}

	// 2. Deduplication inside the window must not reach the receiver again.
	advance(5 * time.Minute)
	if err := lifecycle.Notify(ctx, expiry); err != nil {
		t.Fatalf("Notify duplicate: %v", err)
	}
	if got := sink.count(); got != 1 {
		t.Fatalf("payloads after duplicate = %d, want 1", got)
	}

	// 3. Acknowledgement suppresses the same tier and is durable.
	key := alerts.AlertKey(expiry)
	if changed, err := lifecycle.Acknowledge(ctx, alerts.Match{Key: key}, "oncall", "OPS-33"); err != nil || changed != 1 {
		t.Fatalf("Acknowledge = %d, %v", changed, err)
	}
	acknowledged, err := st.GetAlert(ctx, key)
	if err != nil {
		t.Fatalf("GetAlert ack: %v", err)
	}
	if acknowledged.Status != alerts.StatusAcknowledged || acknowledged.AckNote != "OPS-33" {
		t.Fatalf("acknowledged alert = %+v", acknowledged)
	}
	if err := lifecycle.Notify(ctx, expiry); err != nil {
		t.Fatalf("Notify acknowledged: %v", err)
	}
	if got := sink.count(); got != 1 {
		t.Fatalf("payloads after ack = %d, want 1", got)
	}

	// 4. Severity escalation clears the acknowledgement and notifies.
	escalated := expiry
	escalated.Severity = alerts.SeverityCritical
	escalated.Rule = "expiring-7d"
	escalated.Title = "certificate expiring: e2e.example"
	escalated.Message = "certificate e2e.example matched expiring-7d"
	if err := lifecycle.Notify(ctx, escalated); err != nil {
		t.Fatalf("Notify escalation: %v", err)
	}
	payloads = waitForPayloads(t, sink, 2)
	if payloads[1].Severity != alerts.SeverityCritical || payloads[1].Rule != "expiring-7d" {
		t.Fatalf("escalation payload = %+v", payloads[1])
	}
	escalatedAlert, err := st.GetAlert(ctx, alerts.AlertKey(escalated))
	if err != nil {
		t.Fatalf("GetAlert escalation: %v", err)
	}
	if escalatedAlert.Status != alerts.StatusFiring || escalatedAlert.AckBy != "" {
		t.Fatalf("escalated alert = %+v", escalatedAlert)
	}

	// 5. A silence suppresses new firing events.
	advance(5 * time.Minute)
	silence, err := lifecycle.Silence(ctx, alerts.Match{CertificateID: "cert_e2e"}, now.Add(time.Hour), "oncall", "maintenance")
	if err != nil {
		t.Fatalf("Silence: %v", err)
	}
	if err := lifecycle.Notify(ctx, escalated); err != nil {
		t.Fatalf("Notify silenced: %v", err)
	}
	if got := sink.count(); got != 2 {
		t.Fatalf("payloads after silence = %d, want 2", got)
	}

	// 6. Recovery is delivered even while the alert is silenced, and the
	//    record is resolved.
	if err := lifecycle.ReconcileExpiry(ctx, map[string]string{}); err != nil {
		t.Fatalf("ReconcileExpiry: %v", err)
	}
	payloads = waitForPayloads(t, sink, 3)
	if payloads[2].Type != alerts.EventExpiryRecovered || payloads[2].CertificateID != "cert_e2e" {
		t.Fatalf("recovery payload = %+v", payloads[2])
	}
	resolved, err := st.GetAlert(ctx, alerts.AlertKey(escalated))
	if err != nil {
		t.Fatalf("GetAlert recovery: %v", err)
	}
	if resolved.Status != alerts.StatusResolved || resolved.ResolvedAt == nil {
		t.Fatalf("resolved alert = %+v", resolved)
	}

	// 7. Renewal failure and recovery follow the same persistent path.
	renewal := alerts.Event{
		Type:          alerts.EventRenewalFailed,
		Severity:      alerts.SeverityCritical,
		Title:         "renewal failed: renew.example",
		Message:       "renewal ren_e2e failed",
		CertificateID: "cert_renew",
		PrimaryDomain: "renew.example",
		RenewalID:     "ren_e2e",
	}
	if err := lifecycle.Notify(ctx, renewal); err != nil {
		t.Fatalf("Notify renewal failed: %v", err)
	}
	waitForPayloads(t, sink, 4)
	if err := lifecycle.ResolveRenewal(ctx, "cert_renew", "renewal ren_next succeeded"); err != nil {
		t.Fatalf("ResolveRenewal: %v", err)
	}
	payloads = waitForPayloads(t, sink, 5)
	if payloads[4].Type != alerts.EventRenewalRecovered || payloads[4].CertificateID != "cert_renew" {
		t.Fatalf("renewal recovery payload = %+v", payloads[4])
	}

	// 8. The tick repeats unacknowledged firing alerts and expires silences.
	repeat := alerts.Event{
		Type:          alerts.EventExpiryWarning,
		Severity:      alerts.SeverityWarning,
		Title:         "certificate expiring: repeat.example",
		Message:       "repeat tier",
		CertificateID: "cert_repeat",
		PrimaryDomain: "repeat.example",
		Rule:          "expiring-14d",
	}
	if err := lifecycle.Notify(ctx, repeat); err != nil {
		t.Fatalf("Notify repeat: %v", err)
	}
	waitForPayloads(t, sink, 6)
	advance(62 * time.Minute)
	if err := lifecycle.Tick(ctx); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	payloads = waitForPayloads(t, sink, 7)
	if payloads[6].CertificateID != "cert_repeat" {
		t.Fatalf("repeat payload = %+v", payloads[6])
	}
	repeatAlert, err := st.GetAlert(ctx, alerts.AlertKey(repeat))
	if err != nil {
		t.Fatalf("GetAlert repeat: %v", err)
	}
	if repeatAlert.NotifyCount != 2 {
		t.Fatalf("repeat notify count = %d, want 2", repeatAlert.NotifyCount)
	}
	activeSilences, err := lifecycle.Silences(ctx)
	if err != nil {
		t.Fatalf("Silences: %v", err)
	}
	if len(activeSilences) != 0 {
		t.Fatalf("expired silence still active: %+v", activeSilences)
	}
	if err := lifecycle.Unsilence(ctx, silence.ID); err == nil {
		t.Fatal("Unsilence accepted an already expired silence")
	}
}
