package alerts_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/store"
)

// lifecycleHarness wires the production alert lifecycle stack for scenario
// tests: a real SQLite database, the HTTP webhook receiver, the configured
// templates, and an injectable clock. Each scenario gets an isolated database
// and receiver so assertions cannot leak between tests.
type lifecycleHarness struct {
	t         *testing.T
	store     *store.SQLiteStore
	sink      *webhookSink
	webhook   *alerts.Webhook
	templates *alerts.Templates
	lifecycle *alerts.Lifecycle
	now       time.Time
}

func newLifecycleHarness(t *testing.T) *lifecycleHarness {
	t.Helper()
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
		QueueSize:  64,
	})
	if err != nil {
		t.Fatalf("NewWebhook: %v", err)
	}
	t.Cleanup(func() { _ = webhook.Close(context.Background()) })

	templates, err := alerts.ParseTemplates("[{{.Severity}}] {{.Title}}", "{{.Message}} rule={{.Rule}} days={{.DaysLeft}}")
	if err != nil {
		t.Fatalf("ParseTemplates: %v", err)
	}

	h := &lifecycleHarness{
		t:         t,
		store:     st,
		sink:      sink,
		webhook:   webhook,
		templates: templates,
		now:       time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
	}
	h.rebuild()
	return h
}

func (h *lifecycleHarness) rebuild() {
	h.t.Helper()
	lifecycle, err := alerts.NewLifecycle(h.store, h.webhook, alerts.LifecycleConfig{
		DedupInterval:  20 * time.Minute,
		RepeatInterval: 30 * time.Minute,
		Retention:      24 * time.Hour,
		Templates:      h.templates,
		Now:            func() time.Time { return h.now },
	})
	if err != nil {
		h.t.Fatalf("NewLifecycle: %v", err)
	}
	h.lifecycle = lifecycle
}

func (h *lifecycleHarness) advance(d time.Duration) { h.now = h.now.Add(d) }

func (h *lifecycleHarness) expiry(certID, domain, severity, rule string, days int) alerts.Event {
	notAfter := h.now.Add(time.Duration(days) * 24 * time.Hour)
	return alerts.Event{
		Type:          alerts.EventExpiryWarning,
		Severity:      severity,
		Title:         "certificate expiring: " + domain,
		Message:       "certificate " + domain + " matched " + rule,
		CertificateID: certID,
		PrimaryDomain: domain,
		Rule:          rule,
		DaysLeft:      &days,
		NotAfter:      &notAfter,
	}
}

func notifyEvent(t *testing.T, h *lifecycleHarness, event alerts.Event) {
	t.Helper()
	if err := h.lifecycle.Notify(context.Background(), event); err != nil {
		t.Fatalf("Notify %s: %v", event.Type, err)
	}
}

// TestLifecycleScenarioAckEscalationAndRestart covers the operator flow that
// must survive a serve restart: acknowledge a firing tier, suppress repeats at
// the same severity, clear the acknowledgement when the tier escalates, and
// close the superseded tier without sending a recovery notification.
func TestLifecycleScenarioAckEscalationAndRestart(t *testing.T) {
	ctx := context.Background()
	h := newLifecycleHarness(t)
	info := h.expiry("cert_ack", "ack.example", alerts.SeverityInfo, "expiring-30d", 20)
	notifyEvent(t, h, info)
	first := waitForPayloads(t, h.sink, 1)
	if first[0].Type != alerts.EventExpiryWarning || first[0].Rule != "expiring-30d" {
		t.Fatalf("first payload = %+v", first[0])
	}
	key := alerts.AlertKey(info)

	h.advance(5 * time.Minute)
	notifyEvent(t, h, info)
	if got := h.sink.count(); got != 1 {
		t.Fatalf("payloads after dedup = %d, want 1", got)
	}

	changed, err := h.lifecycle.Acknowledge(ctx, alerts.Match{Key: key}, "alice", "OPS-101")
	if err != nil || changed != 1 {
		t.Fatalf("Acknowledge = %d, %v", changed, err)
	}
	record, err := h.store.GetAlert(ctx, key)
	if err != nil {
		t.Fatalf("GetAlert ack: %v", err)
	}
	if record.Status != alerts.StatusAcknowledged || record.AckBy != "alice" || record.AckNote != "OPS-101" {
		t.Fatalf("acknowledged record = %+v", record)
	}

	h.advance(5 * time.Minute)
	notifyEvent(t, h, info)
	if got := h.sink.count(); got != 1 {
		t.Fatalf("payloads after ack = %d, want 1", got)
	}

	// A fresh Lifecycle must read the durable acknowledgement from SQLite.
	h.rebuild()
	h.advance(5 * time.Minute)
	notifyEvent(t, h, info)
	if got := h.sink.count(); got != 1 {
		t.Fatalf("payloads after restart = %d, want 1", got)
	}
	record, err = h.store.GetAlert(ctx, key)
	if err != nil {
		t.Fatalf("GetAlert after restart: %v", err)
	}
	if record.Status != alerts.StatusAcknowledged {
		t.Fatalf("acknowledgement did not survive restart: %+v", record)
	}

	// Escalation creates a new tier, clears the ack, and notifies.
	critical := h.expiry("cert_ack", "ack.example", alerts.SeverityCritical, "expiring-7d", 5)
	notifyEvent(t, h, critical)
	payloads := waitForPayloads(t, h.sink, 2)
	if payloads[1].Severity != alerts.SeverityCritical || payloads[1].Rule != "expiring-7d" {
		t.Fatalf("escalation payload = %+v", payloads[1])
	}
	escalated, err := h.store.GetAlert(ctx, alerts.AlertKey(critical))
	if err != nil {
		t.Fatalf("GetAlert escalation: %v", err)
	}
	if escalated.Status != alerts.StatusFiring || escalated.AckBy != "" {
		t.Fatalf("escalated record = %+v", escalated)
	}

	// The lower tier is superseded silently: no recovery notification for a
	// same-certificate tier move.
	if err := h.lifecycle.ReconcileExpiry(ctx, map[string]string{"cert_ack": "expiring-7d"}); err != nil {
		t.Fatalf("ReconcileExpiry supersede: %v", err)
	}
	if got := h.sink.count(); got != 2 {
		t.Fatalf("payloads after silent supersede = %d, want 2", got)
	}
	superseded, err := h.store.GetAlert(ctx, key)
	if err != nil {
		t.Fatalf("GetAlert superseded: %v", err)
	}
	if superseded.Status != alerts.StatusResolved || !strings.Contains(superseded.ResolveReason, "superseded by rule expiring-7d") {
		t.Fatalf("superseded record = %+v", superseded)
	}

	// Repeat interval re-notifies the unacknowledged critical tier.
	h.advance(31 * time.Minute)
	if err := h.lifecycle.Tick(ctx); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	payloads = waitForPayloads(t, h.sink, 3)
	if payloads[2].Rule != "expiring-7d" || payloads[2].Severity != alerts.SeverityCritical {
		t.Fatalf("repeat payload = %+v", payloads[2])
	}
}

// TestLifecycleScenarioSilenceRecoveryAndExpiry covers a maintenance window:
// silence suppresses new firing notifications, recovery is still delivered,
// the silence expires on the clock, and a later firing reopens the record.
func TestLifecycleScenarioSilenceRecoveryAndExpiry(t *testing.T) {
	ctx := context.Background()
	h := newLifecycleHarness(t)
	expiry := h.expiry("cert_silence", "silence.example", alerts.SeverityWarning, "expiring-14d", 10)
	notifyEvent(t, h, expiry)
	waitForPayloads(t, h.sink, 1)

	if _, err := h.lifecycle.Silence(ctx, alerts.Match{}, h.now.Add(time.Hour), "alice", ""); !errors.Is(err, alerts.ErrInvalidMatch) {
		t.Fatalf("empty silence error = %v, want ErrInvalidMatch", err)
	}
	silence, err := h.lifecycle.Silence(ctx, alerts.Match{CertificateID: "cert_silence"}, h.now.Add(time.Hour), "alice", "OPS-202 DNS maintenance")
	if err != nil {
		t.Fatalf("Silence: %v", err)
	}
	if silence.ID == "" {
		t.Fatal("Silence returned an empty id")
	}
	active, err := h.lifecycle.Silences(ctx)
	if err != nil {
		t.Fatalf("Silences: %v", err)
	}
	if len(active) != 1 || active[0].ID != silence.ID {
		t.Fatalf("active silences = %+v", active)
	}

	h.advance(10 * time.Minute)
	notifyEvent(t, h, expiry)
	if got := h.sink.count(); got != 1 {
		t.Fatalf("payloads during silence = %d, want 1", got)
	}
	record, err := h.store.GetAlert(ctx, alerts.AlertKey(expiry))
	if err != nil {
		t.Fatalf("GetAlert silenced: %v", err)
	}
	if record.Status != alerts.StatusFiring || record.NotifyCount != 1 {
		t.Fatalf("silenced record = %+v", record)
	}

	// Recovery must bypass the silence and resolve the durable record.
	if err := h.lifecycle.ReconcileExpiry(ctx, map[string]string{}); err != nil {
		t.Fatalf("ReconcileExpiry recovery: %v", err)
	}
	payloads := waitForPayloads(t, h.sink, 2)
	if payloads[1].Type != alerts.EventExpiryRecovered || payloads[1].CertificateID != "cert_silence" {
		t.Fatalf("recovery payload = %+v", payloads[1])
	}
	record, err = h.store.GetAlert(ctx, alerts.AlertKey(expiry))
	if err != nil {
		t.Fatalf("GetAlert recovered: %v", err)
	}
	if record.Status != alerts.StatusResolved || record.ResolvedAt == nil {
		t.Fatalf("resolved record = %+v", record)
	}

	// After the silence expires, a new firing reopens the resolved record.
	h.advance(2 * time.Hour)
	if err := h.lifecycle.Tick(ctx); err != nil {
		t.Fatalf("Tick after silence expiry: %v", err)
	}
	active, err = h.lifecycle.Silences(ctx)
	if err != nil {
		t.Fatalf("Silences after expiry: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("expired silence still active: %+v", active)
	}
	notifyEvent(t, h, expiry)
	payloads = waitForPayloads(t, h.sink, 3)
	if payloads[2].Type != alerts.EventExpiryWarning {
		t.Fatalf("reopened payload = %+v", payloads[2])
	}
	record, err = h.store.GetAlert(ctx, alerts.AlertKey(expiry))
	if err != nil {
		t.Fatalf("GetAlert reopened: %v", err)
	}
	if record.Status != alerts.StatusFiring || record.ResolvedAt != nil {
		t.Fatalf("reopened record = %+v", record)
	}
	if err := h.lifecycle.Unsilence(ctx, silence.ID); err == nil {
		t.Fatal("Unsilence accepted an expired silence")
	}
}

// TestLifecycleScenarioRenewalRecoveryAndReopen covers renewal failures:
// recovery is delivered even after an operator acknowledgement, and a later
// failure reopens the record with the old acknowledgement cleared.
func TestLifecycleScenarioRenewalRecoveryAndReopen(t *testing.T) {
	ctx := context.Background()
	h := newLifecycleHarness(t)
	renewal := alerts.Event{
		Type:          alerts.EventRenewalFailed,
		Severity:      alerts.SeverityCritical,
		Title:         "renewal failed: renew.example",
		Message:       "renewal ren_1 failed",
		CertificateID: "cert_renew",
		PrimaryDomain: "renew.example",
		RenewalID:     "ren_1",
	}
	notifyEvent(t, h, renewal)
	waitForPayloads(t, h.sink, 1)
	key := alerts.AlertKey(renewal)
	changed, err := h.lifecycle.Acknowledge(ctx, alerts.Match{Key: key}, "bob", "OPS-303")
	if err != nil || changed != 1 {
		t.Fatalf("Acknowledge = %d, %v", changed, err)
	}

	if err := h.lifecycle.ResolveRenewal(ctx, "cert_renew", "renewal ren_2 succeeded"); err != nil {
		t.Fatalf("ResolveRenewal: %v", err)
	}
	payloads := waitForPayloads(t, h.sink, 2)
	if payloads[1].Type != alerts.EventRenewalRecovered || payloads[1].CertificateID != "cert_renew" {
		t.Fatalf("renewal recovery payload = %+v", payloads[1])
	}
	record, err := h.store.GetAlert(ctx, key)
	if err != nil {
		t.Fatalf("GetAlert renewal recovery: %v", err)
	}
	if record.Status != alerts.StatusResolved || !strings.Contains(record.ResolveReason, "ren_2 succeeded") {
		t.Fatalf("resolved renewal record = %+v", record)
	}

	h.advance(time.Hour)
	notifyEvent(t, h, renewal)
	payloads = waitForPayloads(t, h.sink, 3)
	if payloads[2].Type != alerts.EventRenewalFailed {
		t.Fatalf("reopened renewal payload = %+v", payloads[2])
	}
	record, err = h.store.GetAlert(ctx, key)
	if err != nil {
		t.Fatalf("GetAlert renewal reopen: %v", err)
	}
	if record.Status != alerts.StatusFiring || record.AckBy != "" {
		t.Fatalf("reopened renewal record = %+v", record)
	}
}

// TestLifecycleScenarioCrossTierSilentSupersede covers a certificate moving
// down the expiry ladder: the old tier closes silently, leaving the ladder
// emits exactly one recovery, and repeated reconciliation is a no-op.
func TestLifecycleScenarioCrossTierSilentSupersede(t *testing.T) {
	ctx := context.Background()
	h := newLifecycleHarness(t)
	info := h.expiry("cert_tier", "tier.example", alerts.SeverityInfo, "expiring-30d", 20)
	warning := h.expiry("cert_tier", "tier.example", alerts.SeverityWarning, "expiring-14d", 10)
	notifyEvent(t, h, info)
	notifyEvent(t, h, warning)
	waitForPayloads(t, h.sink, 2)

	if err := h.lifecycle.ReconcileExpiry(ctx, map[string]string{"cert_tier": "expiring-14d"}); err != nil {
		t.Fatalf("ReconcileExpiry supersede: %v", err)
	}
	if got := h.sink.count(); got != 2 {
		t.Fatalf("payloads after silent supersede = %d, want 2", got)
	}
	oldRecord, err := h.store.GetAlert(ctx, alerts.AlertKey(info))
	if err != nil {
		t.Fatalf("GetAlert old tier: %v", err)
	}
	if oldRecord.Status != alerts.StatusResolved || !strings.Contains(oldRecord.ResolveReason, "superseded by rule expiring-14d") {
		t.Fatalf("old tier record = %+v", oldRecord)
	}
	currentRecord, err := h.store.GetAlert(ctx, alerts.AlertKey(warning))
	if err != nil {
		t.Fatalf("GetAlert current tier: %v", err)
	}
	if currentRecord.Status != alerts.StatusFiring {
		t.Fatalf("current tier record = %+v", currentRecord)
	}

	if err := h.lifecycle.ReconcileExpiry(ctx, map[string]string{}); err != nil {
		t.Fatalf("ReconcileExpiry recovery: %v", err)
	}
	payloads := waitForPayloads(t, h.sink, 3)
	if payloads[2].Type != alerts.EventExpiryRecovered || payloads[2].CertificateID != "cert_tier" {
		t.Fatalf("cross-tier recovery payload = %+v", payloads[2])
	}
	// Recovery notifications are informational, but they retain the rule that
	// was firing so operators can tell which tier recovered.
	if payloads[2].Severity != alerts.SeverityInfo || payloads[2].Rule != "expiring-14d" {
		t.Fatalf("recovery payload = %+v, want info for expiring-14d", payloads[2])
	}
	currentRecord, err = h.store.GetAlert(ctx, alerts.AlertKey(warning))
	if err != nil {
		t.Fatalf("GetAlert resolved current tier: %v", err)
	}
	if currentRecord.Status != alerts.StatusResolved {
		t.Fatalf("resolved current tier record = %+v", currentRecord)
	}

	if err := h.lifecycle.ReconcileExpiry(ctx, map[string]string{}); err != nil {
		t.Fatalf("ReconcileExpiry duplicate: %v", err)
	}
	if got := h.sink.count(); got != 3 {
		t.Fatalf("duplicate recovery payloads = %d, want 3", got)
	}
}
