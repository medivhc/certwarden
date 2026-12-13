package alerts

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// memoryStateStore is the in-memory StateStore used by lifecycle tests. The
// production implementation lives in internal/store and is exercised by the
// store and CLI tests.
type memoryStateStore struct {
	mu       sync.Mutex
	alerts   map[string]Alert
	silences map[string]Silence
	pruned   []time.Time
}

func newMemoryStateStore() *memoryStateStore {
	return &memoryStateStore{alerts: map[string]Alert{}, silences: map[string]Silence{}}
}

func (s *memoryStateStore) GetAlert(_ context.Context, key string) (*Alert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	alert, ok := s.alerts[key]
	if !ok {
		return nil, ErrAlertNotFound
	}
	copy := alert
	return &copy, nil
}

func (s *memoryStateStore) ListAlerts(_ context.Context, match Match) ([]Alert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Alert
	for _, alert := range s.alerts {
		if match.Matches(alert) {
			out = append(out, alert)
		}
	}
	return out, nil
}

func (s *memoryStateStore) PutAlert(_ context.Context, alert Alert) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alerts[alert.Key] = alert
	return nil
}

func (s *memoryStateStore) ListSilences(_ context.Context, now time.Time) ([]Silence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Silence
	for _, silence := range s.silences {
		if now.IsZero() || silence.Until.After(now) {
			out = append(out, silence)
		}
	}
	return out, nil
}

func (s *memoryStateStore) PutSilence(_ context.Context, silence Silence) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.silences[silence.ID] = silence
	return nil
}

func (s *memoryStateStore) DeleteSilence(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.silences[id]; !ok {
		return ErrAlertNotFound
	}
	delete(s.silences, id)
	return nil
}

func (s *memoryStateStore) DeleteExpiredSilences(_ context.Context, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, silence := range s.silences {
		if !silence.Until.After(now) {
			delete(s.silences, id)
		}
	}
	return nil
}

func (s *memoryStateStore) PruneAlerts(_ context.Context, before time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruned = append(s.pruned, before)
	for key, alert := range s.alerts {
		if alert.Status == StatusResolved && alert.ResolvedAt != nil && alert.ResolvedAt.Before(before) {
			delete(s.alerts, key)
		}
	}
	return nil
}

type recordingNotifier struct {
	mu     sync.Mutex
	events []Event
	err    error
}

func (n *recordingNotifier) Notify(_ context.Context, event Event) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return n.err
	}
	n.events = append(n.events, event)
	return nil
}

func (n *recordingNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.events)
}

func (n *recordingNotifier) last() Event {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.events) == 0 {
		return Event{}
	}
	return n.events[len(n.events)-1]
}

type lifecycleFixture struct {
	lifecycle *Lifecycle
	store     *memoryStateStore
	notifier  *recordingNotifier
	now       time.Time
}

func newLifecycleFixture(t *testing.T, cfg LifecycleConfig) *lifecycleFixture {
	t.Helper()
	fixture := &lifecycleFixture{
		store:    newMemoryStateStore(),
		notifier: &recordingNotifier{},
		now:      time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
	}
	cfg.Now = func() time.Time { return fixture.now }
	lifecycle, err := NewLifecycle(fixture.store, fixture.notifier, cfg)
	if err != nil {
		t.Fatalf("NewLifecycle: %v", err)
	}
	fixture.lifecycle = lifecycle
	return fixture
}

func (f *lifecycleFixture) advance(d time.Duration) { f.now = f.now.Add(d) }

func expiryEvent(certID, domain, rule, severity string) Event {
	return Event{
		Type:          EventExpiryWarning,
		Severity:      severity,
		Title:         "certificate expiring: " + domain,
		Message:       "certificate " + domain + " matched " + rule,
		CertificateID: certID,
		PrimaryDomain: domain,
		Rule:          rule,
	}
}

func TestLifecycleDeduplicatesAndEscalates(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{DedupInterval: time.Hour})
	ctx := context.Background()

	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_1", "example.com", "30d", SeverityInfo)); err != nil {
		t.Fatalf("first Notify: %v", err)
	}
	fixture.advance(10 * time.Minute)
	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_1", "example.com", "30d", SeverityInfo)); err != nil {
		t.Fatalf("second Notify: %v", err)
	}
	if got := fixture.notifier.count(); got != 1 {
		t.Fatalf("notifications inside dedup window = %d, want 1", got)
	}
	fixture.advance(51 * time.Minute)
	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_1", "example.com", "30d", SeverityInfo)); err != nil {
		t.Fatalf("third Notify: %v", err)
	}
	if got := fixture.notifier.count(); got != 2 {
		t.Fatalf("notifications after dedup window = %d, want 2", got)
	}
	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_1", "example.com", "30d", SeverityWarning)); err != nil {
		t.Fatalf("escalating Notify: %v", err)
	}
	if got := fixture.notifier.count(); got != 3 {
		t.Fatalf("escalation should bypass dedup, notifications = %d, want 3", got)
	}
	alert, err := fixture.store.GetAlert(ctx, AlertKey(expiryEvent("cert_1", "example.com", "30d", "")))
	if err != nil {
		t.Fatalf("GetAlert: %v", err)
	}
	if alert.Severity != SeverityWarning || alert.NotifyCount != 3 || alert.Status != StatusFiring {
		t.Fatalf("alert record = %+v", alert)
	}
}

func TestLifecycleAcknowledgeSuppressesUntilEscalation(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{DedupInterval: 0})
	ctx := context.Background()
	event := expiryEvent("cert_1", "example.com", "30d", SeverityWarning)
	if err := fixture.lifecycle.Notify(ctx, event); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	changed, err := fixture.lifecycle.Acknowledge(ctx, Match{CertificateID: "cert_1"}, "oncall", "renewal ticket OPS-42")
	if err != nil || changed != 1 {
		t.Fatalf("Acknowledge = %d, %v", changed, err)
	}
	if err := fixture.lifecycle.Notify(ctx, event); err != nil {
		t.Fatalf("acknowledged Notify: %v", err)
	}
	if got := fixture.notifier.count(); got != 1 {
		t.Fatalf("acknowledged alert re-notified: %d", got)
	}
	escalated := expiryEvent("cert_1", "example.com", "30d", SeverityCritical)
	if err := fixture.lifecycle.Notify(ctx, escalated); err != nil {
		t.Fatalf("escalated Notify: %v", err)
	}
	if got := fixture.notifier.count(); got != 2 {
		t.Fatalf("escalation after ack = %d notifications, want 2", got)
	}
	alert, err := fixture.store.GetAlert(ctx, AlertKey(event))
	if err != nil {
		t.Fatalf("GetAlert: %v", err)
	}
	if alert.AckBy != "" || alert.AckAt != nil || alert.Status != StatusFiring {
		t.Fatalf("escalation should clear ack, alert = %+v", alert)
	}
}

func TestLifecycleSilenceSuppressesButRecoveryStillSends(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{DedupInterval: time.Minute})
	ctx := context.Background()
	if _, err := fixture.lifecycle.Silence(ctx, Match{CertificateID: "cert_1"}, fixture.now.Add(2*time.Hour), "oncall", "maintenance"); err != nil {
		t.Fatalf("Silence: %v", err)
	}
	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_1", "example.com", "30d", SeverityWarning)); err != nil {
		t.Fatalf("silenced Notify: %v", err)
	}
	if got := fixture.notifier.count(); got != 0 {
		t.Fatalf("silenced notification delivered: %d", got)
	}
	if err := fixture.lifecycle.ReconcileExpiry(ctx, map[string]string{}); err != nil {
		t.Fatalf("ReconcileExpiry: %v", err)
	}
	if got := fixture.notifier.count(); got != 1 {
		t.Fatalf("recovery notifications = %d, want 1", got)
	}
	if event := fixture.notifier.last(); event.Type != EventExpiryRecovered {
		t.Fatalf("recovery type = %q", event.Type)
	}
}

func TestLifecycleReconcileExpiryRules(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{DedupInterval: time.Hour})
	ctx := context.Background()
	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_1", "one.example", "30d", SeverityInfo)); err != nil {
		t.Fatalf("Notify 30d: %v", err)
	}
	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_2", "two.example", "30d", SeverityInfo)); err != nil {
		t.Fatalf("Notify second: %v", err)
	}
	fixture.advance(time.Minute)
	// cert_1 escalates to a new tier: the old tier resolves silently.
	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_1", "one.example", "7d", SeverityWarning)); err != nil {
		t.Fatalf("Notify 7d: %v", err)
	}
	delivered := fixture.notifier.count()
	if err := fixture.lifecycle.ReconcileExpiry(ctx, map[string]string{"cert_1": "7d", "cert_2": "30d"}); err != nil {
		t.Fatalf("ReconcileExpiry: %v", err)
	}
	if got := fixture.notifier.count(); got != delivered {
		t.Fatalf("superseded tier sent %d extra notifications", got-delivered)
	}
	old, err := fixture.store.GetAlert(ctx, AlertKey(expiryEvent("cert_1", "one.example", "30d", "")))
	if err != nil {
		t.Fatalf("GetAlert old tier: %v", err)
	}
	if old.Status != StatusResolved || old.ResolveReason == "" {
		t.Fatalf("old tier = %+v", old)
	}
	// cert_2 leaves the window: a recovery notification is emitted.
	if err := fixture.lifecycle.ReconcileExpiry(ctx, map[string]string{"cert_1": "7d"}); err != nil {
		t.Fatalf("ReconcileExpiry recovery: %v", err)
	}
	if got := fixture.notifier.count(); got != delivered+1 {
		t.Fatalf("recovery notifications = %d, want %d", got, delivered+1)
	}
	recovered := fixture.notifier.last()
	if recovered.Type != EventExpiryRecovered || recovered.CertificateID != "cert_2" {
		t.Fatalf("recovery event = %+v", recovered)
	}
}

func TestLifecycleResolveRenewal(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{})
	ctx := context.Background()
	failure := Event{
		Type:          EventRenewalFailed,
		Severity:      SeverityCritical,
		Title:         "renewal failed",
		CertificateID: "cert_1",
		PrimaryDomain: "example.com",
		RenewalID:     "ren_1",
	}
	if err := fixture.lifecycle.Notify(ctx, failure); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if err := fixture.lifecycle.ResolveRenewal(ctx, "cert_1", "renewal ren_2 succeeded"); err != nil {
		t.Fatalf("ResolveRenewal: %v", err)
	}
	if got := fixture.notifier.count(); got != 2 {
		t.Fatalf("notifications = %d, want 2", got)
	}
	recovered := fixture.notifier.last()
	if recovered.Type != EventRenewalRecovered || recovered.RenewalID != "ren_1" {
		t.Fatalf("recovery event = %+v", recovered)
	}
	alert, err := fixture.store.GetAlert(ctx, AlertKey(failure))
	if err != nil {
		t.Fatalf("GetAlert: %v", err)
	}
	if alert.Status != StatusResolved || alert.ResolvedAt == nil {
		t.Fatalf("alert = %+v", alert)
	}
	// Repeated recovery calls are idempotent.
	if err := fixture.lifecycle.ResolveRenewal(ctx, "cert_1", "again"); err != nil {
		t.Fatalf("second ResolveRenewal: %v", err)
	}
	if got := fixture.notifier.count(); got != 2 {
		t.Fatalf("second recovery notifications = %d, want 2", got)
	}
}

func TestLifecycleRepeatTickAndPrune(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{RepeatInterval: time.Hour, Retention: 24 * time.Hour})
	ctx := context.Background()
	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_1", "example.com", "30d", SeverityInfo)); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if _, err := fixture.lifecycle.Acknowledge(ctx, Match{Key: AlertKey(expiryEvent("cert_1", "example.com", "30d", ""))}, "oncall", ""); err != nil {
		t.Fatalf("Acknowledge: %v", err)
	}
	fixture.advance(2 * time.Hour)
	if err := fixture.lifecycle.Tick(ctx); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if got := fixture.notifier.count(); got != 1 {
		t.Fatalf("acknowledged alert repeated: %d", got)
	}
	if len(fixture.store.pruned) != 1 {
		t.Fatalf("prune calls = %d, want 1", len(fixture.store.pruned))
	}

	other := newLifecycleFixture(t, LifecycleConfig{RepeatInterval: time.Hour})
	if err := other.lifecycle.Notify(ctx, expiryEvent("cert_2", "two.example", "7d", SeverityWarning)); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	other.advance(2 * time.Hour)
	if err := other.lifecycle.Tick(ctx); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if got := other.notifier.count(); got != 2 {
		t.Fatalf("repeat notifications = %d, want 2", got)
	}
	alert, _ := other.store.GetAlert(ctx, AlertKey(expiryEvent("cert_2", "two.example", "7d", "")))
	if alert.NotifyCount != 2 {
		t.Fatalf("notify count = %d", alert.NotifyCount)
	}
}

func TestLifecycleThrottleBudget(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{
		DedupInterval:    0,
		ThrottleInterval: time.Minute,
		MaxPerInterval:   2,
	})
	ctx := context.Background()
	for _, id := range []string{"cert_1", "cert_2"} {
		if err := fixture.lifecycle.Notify(ctx, expiryEvent(id, id+".example", "30d", SeverityInfo)); err != nil {
			t.Fatalf("Notify %s: %v", id, err)
		}
	}
	err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_3", "three.example", "30d", SeverityInfo))
	if !errors.Is(err, ErrThrottled) {
		t.Fatalf("third Notify = %v, want ErrThrottled", err)
	}
	fixture.advance(2 * time.Minute)
	if err := fixture.lifecycle.Notify(ctx, expiryEvent("cert_3", "three.example", "30d", SeverityInfo)); err != nil {
		t.Fatalf("Notify after window: %v", err)
	}
	if got := fixture.notifier.count(); got != 3 {
		t.Fatalf("notifications = %d, want 3", got)
	}
}

func TestLifecycleReopensResolvedAlert(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{DedupInterval: 0})
	ctx := context.Background()
	event := expiryEvent("cert_1", "example.com", "30d", SeverityInfo)
	if err := fixture.lifecycle.Notify(ctx, event); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if _, err := fixture.lifecycle.Resolve(ctx, Match{CertificateID: "cert_1"}, "manual"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	fixture.advance(time.Minute)
	if err := fixture.lifecycle.Notify(ctx, event); err != nil {
		t.Fatalf("Notify after resolve: %v", err)
	}
	alert, err := fixture.store.GetAlert(ctx, AlertKey(event))
	if err != nil {
		t.Fatalf("GetAlert: %v", err)
	}
	if alert.Status != StatusFiring || alert.ResolvedAt != nil {
		t.Fatalf("reopened alert = %+v", alert)
	}
}

func TestLifecycleDeliveryFailureKeepsAlertFiring(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{DedupInterval: 0})
	ctx := context.Background()
	fixture.notifier.err = errors.New("receiver down")
	event := expiryEvent("cert_1", "example.com", "30d", SeverityInfo)
	if err := fixture.lifecycle.Notify(ctx, event); err == nil {
		t.Fatal("Notify succeeded with a failing notifier")
	}
	alert, err := fixture.store.GetAlert(ctx, AlertKey(event))
	if err != nil {
		t.Fatalf("GetAlert: %v", err)
	}
	if alert.Status != StatusFiring || alert.LastNotifiedAt != nil {
		t.Fatalf("failed delivery alert = %+v", alert)
	}
	fixture.notifier.err = nil
	if err := fixture.lifecycle.Notify(ctx, event); err != nil {
		t.Fatalf("retry Notify: %v", err)
	}
	if got := fixture.notifier.count(); got != 1 {
		t.Fatalf("retry notifications = %d", got)
	}
}

func TestLifecycleValidation(t *testing.T) {
	_, err := NewLifecycle(nil, nil, LifecycleConfig{})
	if err == nil {
		t.Fatal("NewLifecycle accepted a nil store")
	}
	store := newMemoryStateStore()
	if _, err := NewLifecycle(store, nil, LifecycleConfig{DedupInterval: -time.Second}); err == nil {
		t.Fatal("NewLifecycle accepted a negative dedup interval")
	}
	if _, err := NewLifecycle(store, nil, LifecycleConfig{MaxPerInterval: -1}); err == nil {
		t.Fatal("NewLifecycle accepted a negative budget")
	}
	var nilLifecycle *Lifecycle
	if _, err := nilLifecycle.Acknowledge(context.Background(), Match{Key: "x"}, "", ""); err == nil {
		t.Fatal("nil lifecycle acknowledged an alert")
	}
}

func TestMatchEmptyAndWildcards(t *testing.T) {
	if !(Match{}).Empty() {
		t.Fatal("empty match reported non-empty")
	}
	alert := Alert{Key: "k", Type: EventExpiryWarning, CertificateID: "cert_1", Rule: "30d", PrimaryDomain: "example.com", Severity: SeverityInfo}
	if !(Match{CertificateID: "cert_1"}).Matches(alert) {
		t.Fatal("wildcard match did not match")
	}
	if (Match{CertificateID: "cert_2"}).Matches(alert) {
		t.Fatal("match accepted a different certificate")
	}
	if (Match{Type: EventRenewalFailed}).Matches(alert) {
		t.Fatal("match accepted a different type")
	}
}

func TestAcknowledgeRejectsEmptyMatch(t *testing.T) {
	fixture := newLifecycleFixture(t, LifecycleConfig{})
	if _, err := fixture.lifecycle.Acknowledge(context.Background(), Match{}, "oncall", ""); !errors.Is(err, ErrInvalidMatch) {
		t.Fatalf("Acknowledge = %v, want ErrInvalidMatch", err)
	}
	if _, err := fixture.lifecycle.Silence(context.Background(), Match{}, fixture.now.Add(time.Hour), "oncall", ""); !errors.Is(err, ErrInvalidMatch) {
		t.Fatalf("Silence = %v, want ErrInvalidMatch", err)
	}
	if _, err := fixture.lifecycle.Silence(context.Background(), Match{Key: "k"}, fixture.now.Add(-time.Hour), "oncall", ""); err == nil {
		t.Fatal("Silence accepted a past end time")
	}
}
