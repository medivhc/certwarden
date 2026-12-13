package alerts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
)

// Alert lifecycle states persisted in the alert state store.
const (
	StatusFiring       = "firing"
	StatusAcknowledged = "acknowledged"
	StatusResolved     = "resolved"
)

// Lifecycle errors. Callers can compare with errors.Is to distinguish a
// deliberate drop (silenced, acknowledged, throttled) from a delivery failure.
var (
	// ErrAlertNotFound is returned when a filter matches no alert.
	ErrAlertNotFound = errors.New("alerts: alert not found")
	// ErrThrottled is returned when the global notification budget for the
	// current window is exhausted. The alert state is left untouched so the
	// next tick can retry.
	ErrThrottled = errors.New("alerts: notification throttled")
	// ErrInvalidMatch is returned when a filter would match every alert and
	// therefore could not safely be used for acknowledgement or silencing.
	ErrInvalidMatch = errors.New("alerts: filter must select at least one field")
)

// Match selects alerts and silences. Empty fields are wildcards. Match values
// are exact, case-sensitive strings; use AlertKey for a precise single alert.
type Match struct {
	Key           string `json:"key,omitempty"`
	Type          string `json:"type,omitempty"`
	CertificateID string `json:"certificate_id,omitempty"`
	Rule          string `json:"rule,omitempty"`
	PrimaryDomain string `json:"primary_domain,omitempty"`
	Severity      string `json:"severity,omitempty"`
}

// Empty reports whether the match has no constraints.
func (m Match) Empty() bool { return m == Match{} }

// Matches reports whether an alert satisfies every non-empty field.
func (m Match) Matches(a Alert) bool {
	if m.Key != "" && m.Key != a.Key {
		return false
	}
	if m.Type != "" && m.Type != a.Type {
		return false
	}
	if m.CertificateID != "" && m.CertificateID != a.CertificateID {
		return false
	}
	if m.Rule != "" && m.Rule != a.Rule {
		return false
	}
	if m.PrimaryDomain != "" && m.PrimaryDomain != a.PrimaryDomain {
		return false
	}
	if m.Severity != "" && m.Severity != a.Severity {
		return false
	}
	return true
}

// Alert is the durable lifecycle record for one alert identity. The last
// delivered event is retained so repeat notifications can replay it without
// re-deriving certificate state.
type Alert struct {
	Key            string     `json:"key"`
	Type           string     `json:"type"`
	CertificateID  string     `json:"certificate_id,omitempty"`
	Rule           string     `json:"rule,omitempty"`
	PrimaryDomain  string     `json:"primary_domain,omitempty"`
	Severity       string     `json:"severity,omitempty"`
	Status         string     `json:"status"`
	FirstSeenAt    time.Time  `json:"first_seen_at"`
	LastSeenAt     time.Time  `json:"last_seen_at"`
	LastNotifiedAt *time.Time `json:"last_notified_at,omitempty"`
	NotifyCount    int        `json:"notify_count"`
	AckBy          string     `json:"ack_by,omitempty"`
	AckNote        string     `json:"ack_note,omitempty"`
	AckAt          *time.Time `json:"ack_at,omitempty"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
	ResolveReason  string     `json:"resolve_reason,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
	Event          Event      `json:"event"`
}

// Silent reports whether the alert is acknowledged or resolved. Firing alerts
// remain eligible for repeat notifications.
func (a Alert) Silent() bool {
	return a.Status == StatusAcknowledged || a.Status == StatusResolved
}

// Silence suppresses matching notifications until Until. The match is stored
// on the silence so a single row can cover a certificate, a rule, a domain, or
// any combination.
type Silence struct {
	ID        string    `json:"id"`
	Match     Match     `json:"match"`
	CreatedBy string    `json:"created_by"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Until     time.Time `json:"until"`
}

// StateStore persists alert lifecycle records and silences. It is implemented
// by the SQLite store in production and by in-memory fakes in tests.
type StateStore interface {
	GetAlert(ctx context.Context, key string) (*Alert, error)
	ListAlerts(ctx context.Context, match Match) ([]Alert, error)
	PutAlert(ctx context.Context, alert Alert) error
	ListSilences(ctx context.Context, now time.Time) ([]Silence, error)
	PutSilence(ctx context.Context, silence Silence) error
	DeleteSilence(ctx context.Context, id string) error
	DeleteExpiredSilences(ctx context.Context, now time.Time) error
	PruneAlerts(ctx context.Context, before time.Time) error
}

// LifecycleConfig controls acknowledgement, silence, deduplication, and
// recovery behaviour. Zero values are safe defaults.
type LifecycleConfig struct {
	// DedupInterval is the minimum gap between two notifications for the same
	// alert identity. Zero disables deduplication; config package applies the
	// documented one-hour default.
	DedupInterval time.Duration
	// RepeatInterval re-notifies unacknowledged, unsilenced firing alerts.
	// Zero disables periodic repeats; callers still drive repeats through
	// fresh events (for example renewal retries).
	RepeatInterval time.Duration
	// ThrottleInterval and MaxPerInterval bound how many notifications the
	// lifecycle emits in one window. MaxPerInterval <= 0 disables the budget.
	ThrottleInterval time.Duration
	MaxPerInterval   int
	// Retention prunes resolved alerts older than this. Zero keeps resolved
	// records forever; config package applies the documented seven-day default.
	Retention time.Duration
	// Templates optionally rewrites title and message before delivery.
	Templates *Templates
	// Logger receives lifecycle diagnostics. Nil uses slog.Default().
	Logger *slog.Logger
	// Now is injectable for deterministic tests.
	Now func() time.Time
}

// Lifecycle wraps a Notifier with durable acknowledgement, silence,
// deduplication, throttling, repeat, and recovery-notification semantics.
//
// It keeps no per-alert state in memory: every decision reads and writes the
// StateStore, so `warden-server alerts ack` can change the behaviour of a
// running serve process.
type Lifecycle struct {
	store StateStore
	next  Notifier
	cfg   LifecycleConfig
	log   *slog.Logger
	now   func() time.Time

	mu          sync.Mutex
	windowStart time.Time
	windowCount int
}

// NewLifecycle validates cfg and returns a lifecycle manager. next may be nil
// when the manager is used only for inspection or acknowledgement, but Notify
// then returns an error.
func NewLifecycle(store StateStore, next Notifier, cfg LifecycleConfig) (*Lifecycle, error) {
	if store == nil {
		return nil, errors.New("alerts: lifecycle requires a state store")
	}
	if cfg.DedupInterval < 0 {
		return nil, errors.New("alerts: dedup interval must not be negative")
	}
	if cfg.RepeatInterval < 0 {
		return nil, errors.New("alerts: repeat interval must not be negative")
	}
	if cfg.ThrottleInterval < 0 || cfg.MaxPerInterval < 0 {
		return nil, errors.New("alerts: throttle settings must not be negative")
	}
	if cfg.MaxPerInterval > 0 && cfg.ThrottleInterval == 0 {
		cfg.ThrottleInterval = time.Minute
	}
	if cfg.Retention < 0 {
		return nil, errors.New("alerts: retention must not be negative")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Lifecycle{store: store, next: next, cfg: cfg, log: logger, now: now}, nil
}

// AlertKey is the stable identity of an alert. Rule is included so moving from
// one expiry tier to a more urgent tier creates a new alert rather than
// silently mutating the old one.
func AlertKey(event Event) string {
	return event.Type + "\x00" + event.CertificateID + "\x00" + event.Rule
}

// Notify records a firing event and delivers it when the lifecycle allows.
// Deliberate drops (duplicate, acknowledged, silenced, throttled) are reported
// as nil except ErrThrottled, which is a budget signal callers may log.
func (l *Lifecycle) Notify(ctx context.Context, event Event) error {
	if l == nil {
		return errors.New("alerts: nil lifecycle")
	}
	if err := ctxError(ctx); err != nil {
		return err
	}
	now := l.now().UTC()
	event, err := prepareEvent(event, now)
	if err != nil {
		return err
	}
	if l.cfg.Templates != nil {
		event, err = l.cfg.Templates.Apply(event)
		if err != nil {
			return err
		}
	}
	if isRecoveryType(event.Type) {
		return l.deliverRecoveryEvent(ctx, event, now)
	}
	if l.next == nil {
		return errors.New("alerts: lifecycle has no delivery channel")
	}

	key := AlertKey(event)
	previous, err := l.store.GetAlert(ctx, key)
	if err != nil && !errors.Is(err, ErrAlertNotFound) {
		return err
	}
	alert := Alert{Key: key, Type: event.Type, CertificateID: event.CertificateID, Rule: event.Rule}
	if previous != nil {
		alert = *previous
	}
	if alert.Status == "" {
		alert.Status = StatusFiring
	}
	if alert.Status == StatusResolved {
		// The condition fired again after recovery: reopen the record and
		// clear the previous resolution and acknowledgement.
		alert.Status = StatusFiring
		alert.ResolvedAt = nil
		alert.ResolveReason = ""
		alert.AckBy = ""
		alert.AckNote = ""
		alert.AckAt = nil
		alert.FirstSeenAt = now
	}
	if alert.FirstSeenAt.IsZero() {
		alert.FirstSeenAt = now
	}
	alert.LastSeenAt = now
	alert.Event = event
	alert.UpdatedAt = now

	silenced, err := l.silenced(ctx, alert, now)
	if err != nil {
		return err
	}
	if silenced {
		alert.Severity = event.Severity
		alert.PrimaryDomain = event.PrimaryDomain
		if err := l.store.PutAlert(ctx, alert); err != nil {
			return err
		}
		l.log.Debug("alerts: notification silenced", "alert", key)
		return nil
	}

	escalated := severityRank(event.Severity) > severityRank(alert.Severity)
	if alert.Status == StatusAcknowledged && !escalated {
		alert.Severity = event.Severity
		alert.PrimaryDomain = event.PrimaryDomain
		if err := l.store.PutAlert(ctx, alert); err != nil {
			return err
		}
		l.log.Debug("alerts: notification acknowledged", "alert", key, "ack_by", alert.AckBy)
		return nil
	}
	if alert.Status == StatusFiring && !escalated && alert.LastNotifiedAt != nil &&
		l.cfg.DedupInterval > 0 && now.Sub(*alert.LastNotifiedAt) < l.cfg.DedupInterval {
		alert.Severity = event.Severity
		alert.PrimaryDomain = event.PrimaryDomain
		if err := l.store.PutAlert(ctx, alert); err != nil {
			return err
		}
		return nil
	}
	if !l.allow(now) {
		return ErrThrottled
	}

	if err := l.next.Notify(ctx, event); err != nil {
		alert.Severity = event.Severity
		alert.PrimaryDomain = event.PrimaryDomain
		// Persist observation state but not LastNotifiedAt: a failed delivery
		// must be retried on the next event or repeat tick.
		if putErr := l.store.PutAlert(ctx, alert); putErr != nil {
			return errors.Join(err, putErr)
		}
		return err
	}
	if escalated {
		alert.AckBy = ""
		alert.AckNote = ""
		alert.AckAt = nil
	}
	alert.Status = StatusFiring
	alert.Severity = event.Severity
	alert.PrimaryDomain = event.PrimaryDomain
	alert.LastNotifiedAt = &now
	alert.NotifyCount++
	return l.store.PutAlert(ctx, alert)
}

// deliverRecoveryEvent forwards an explicit recovery event and closes every
// matching firing record. Recover generates its own events; this path supports
// callers that already know the original alert is gone.
func (l *Lifecycle) deliverRecoveryEvent(ctx context.Context, event Event, now time.Time) error {
	if l.next != nil && !l.allow(now) {
		// Leave the source alerts firing so the next tick retries the
		// recovery instead of dropping it silently.
		return ErrThrottled
	}
	sourceType := EventExpiryWarning
	if event.Type == EventRenewalRecovered {
		sourceType = EventRenewalFailed
	}
	records, err := l.store.ListAlerts(ctx, Match{CertificateID: event.CertificateID, Type: sourceType})
	if err != nil {
		return err
	}
	for _, record := range records {
		if record.Status == StatusResolved {
			continue
		}
		if err := l.markResolved(ctx, record, "recovery event", now); err != nil {
			return err
		}
	}
	if l.next == nil {
		return nil
	}
	if err := l.next.Notify(ctx, event); err != nil {
		return err
	}
	Trace(ctx, event)
	return nil
}

// Acknowledge marks every non-resolved alert matching match as acknowledged.
// Repeated notifications for the same or lower severity are suppressed until
// the alert resolves or escalates. Returns the number of changed alerts.
func (l *Lifecycle) Acknowledge(ctx context.Context, match Match, by, note string) (int, error) {
	if l == nil {
		return 0, errors.New("alerts: nil lifecycle")
	}
	if match.Empty() {
		return 0, ErrInvalidMatch
	}
	alerts, err := l.store.ListAlerts(ctx, match)
	if err != nil {
		return 0, err
	}
	now := l.now().UTC()
	by = strings.TrimSpace(by)
	if by == "" {
		by = "operator"
	}
	changed := 0
	for _, alert := range alerts {
		if alert.Status == StatusResolved {
			continue
		}
		alert.Status = StatusAcknowledged
		alert.AckBy = by
		alert.AckNote = strings.TrimSpace(note)
		alert.AckAt = &now
		alert.UpdatedAt = now
		if err := l.store.PutAlert(ctx, alert); err != nil {
			return changed, err
		}
		changed++
	}
	if changed == 0 {
		return 0, ErrAlertNotFound
	}
	return changed, nil
}

// Silence suppresses matching notifications until the requested time. The
// match must select at least one field; an empty match is rejected so an
// operator cannot accidentally mute every alert.
func (l *Lifecycle) Silence(ctx context.Context, match Match, until time.Time, by, note string) (Silence, error) {
	if l == nil {
		return Silence{}, errors.New("alerts: nil lifecycle")
	}
	if match.Empty() {
		return Silence{}, ErrInvalidMatch
	}
	now := l.now().UTC()
	until = until.UTC()
	if !until.After(now) {
		return Silence{}, errors.New("alerts: silence must end in the future")
	}
	by = strings.TrimSpace(by)
	if by == "" {
		by = "operator"
	}
	silence := Silence{
		ID:        newSilenceID(),
		Match:     match,
		CreatedBy: by,
		Note:      strings.TrimSpace(note),
		CreatedAt: now,
		Until:     until,
	}
	if err := l.store.PutSilence(ctx, silence); err != nil {
		return Silence{}, err
	}
	l.log.Info("alerts: silenced", "silence", silence.ID, "until", until, "by", by)
	return silence, nil
}

// Unsilence removes a silence by id.
func (l *Lifecycle) Unsilence(ctx context.Context, id string) error {
	if l == nil {
		return errors.New("alerts: nil lifecycle")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("alerts: silence id is required")
	}
	return l.store.DeleteSilence(ctx, id)
}

// Silences lists active silences at the current time.
func (l *Lifecycle) Silences(ctx context.Context) ([]Silence, error) {
	if l == nil {
		return nil, errors.New("alerts: nil lifecycle")
	}
	return l.store.ListSilences(ctx, l.now().UTC())
}

// Alerts lists alert records matching the filter.
func (l *Lifecycle) Alerts(ctx context.Context, match Match) ([]Alert, error) {
	if l == nil {
		return nil, errors.New("alerts: nil lifecycle")
	}
	return l.store.ListAlerts(ctx, match)
}

// ReconcileExpiry resolves expiry alerts that are no longer active. active maps
// certificate IDs to the rule they currently match. A certificate that left the
// ladder entirely produces a certificate.recovered event; one that merely moved
// to a different tier is resolved silently because the new tier already sent
// its own notification.
func (l *Lifecycle) ReconcileExpiry(ctx context.Context, active map[string]string) error {
	if l == nil {
		return nil
	}
	alerts, err := l.store.ListAlerts(ctx, Match{Type: EventExpiryWarning})
	if err != nil {
		return err
	}
	now := l.now().UTC()
	var errs []error
	for _, group := range groupAlerts(alerts) {
		certID := group[0].CertificateID
		rule, stillActive := active[certID]
		if stillActive {
			// A certificate that moved to a different tier keeps only the
			// record for the active rule; older tiers are closed silently so
			// the ladder does not accumulate firing rows.
			for _, alert := range group {
				if alert.Rule == rule {
					continue
				}
				if err := l.resolve(ctx, alert, "superseded by rule "+rule, now, true); err != nil {
					errs = append(errs, err)
				}
			}
			continue
		}
		// The certificate left the ladder entirely. Emit exactly one recovery
		// event per certificate even when several tier records were firing,
		// then close the remaining rows silently.
		for i, alert := range group {
			silent := i > 0
			if err := l.resolve(ctx, alert, "certificate left the expiry window", now, silent); err != nil {
				errs = append(errs, err)
				break
			}
		}
	}
	return errors.Join(errs...)
}

// groupAlerts filters resolved records and groups the rest by certificate. The
// groups are ordered by certificate ID and each group is ordered most urgent
// first, so a recovery notification carries the highest severity that was
// firing when several tiers were open at once.
func groupAlerts(records []Alert) [][]Alert {
	grouped := make(map[string][]Alert, len(records))
	for _, alert := range records {
		if alert.Status == StatusResolved {
			continue
		}
		grouped[alert.CertificateID] = append(grouped[alert.CertificateID], alert)
	}
	ids := make([]string, 0, len(grouped))
	for id := range grouped {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([][]Alert, 0, len(ids))
	for _, id := range ids {
		group := grouped[id]
		sort.SliceStable(group, func(i, j int) bool {
			if rankI, rankJ := severityRank(group[i].Severity), severityRank(group[j].Severity); rankI != rankJ {
				return rankI > rankJ
			}
			if !group[i].LastSeenAt.Equal(group[j].LastSeenAt) {
				return group[i].LastSeenAt.After(group[j].LastSeenAt)
			}
			return group[i].Key < group[j].Key
		})
		out = append(out, group)
	}
	return out
}

// ResolveRenewal emits renewal.recovered for a certificate whose renewal has
// succeeded, clearing any prior renewal failure alert.
func (l *Lifecycle) ResolveRenewal(ctx context.Context, certificateID, reason string) error {
	if l == nil {
		return nil
	}
	alerts, err := l.store.ListAlerts(ctx, Match{Type: EventRenewalFailed, CertificateID: certificateID})
	if err != nil {
		return err
	}
	now := l.now().UTC()
	var errs []error
	for _, group := range groupAlerts(alerts) {
		for i, alert := range group {
			silent := i > 0
			if err := l.resolve(ctx, alert, reason, now, silent); err != nil {
				errs = append(errs, err)
				break
			}
		}
	}
	return errors.Join(errs...)
}

// Resolve marks a single alert resolved without emitting a notification. It is
// used by the CLI when an operator has already confirmed the condition.
func (l *Lifecycle) Resolve(ctx context.Context, match Match, reason string) (int, error) {
	if l == nil {
		return 0, errors.New("alerts: nil lifecycle")
	}
	if match.Empty() {
		return 0, ErrInvalidMatch
	}
	alerts, err := l.store.ListAlerts(ctx, match)
	if err != nil {
		return 0, err
	}
	now := l.now().UTC()
	changed := 0
	for _, alert := range alerts {
		if alert.Status == StatusResolved {
			continue
		}
		if err := l.resolve(ctx, alert, reason, now, true); err != nil {
			return changed, err
		}
		changed++
	}
	if changed == 0 {
		return 0, ErrAlertNotFound
	}
	return changed, nil
}

// Tick runs periodic work: repeat unacknowledged firing alerts, expire
// silences, and prune old resolved records. Callers should invoke it on the
// scheduler tick so the lifecycle does not need its own goroutine.
func (l *Lifecycle) Tick(ctx context.Context) error {
	if l == nil {
		return nil
	}
	now := l.now().UTC()
	var errs []error
	if l.cfg.RepeatInterval > 0 && l.next != nil {
		alerts, err := l.store.ListAlerts(ctx, Match{})
		if err != nil {
			return err
		}
		silences, err := l.store.ListSilences(ctx, now)
		if err != nil {
			return err
		}
		for _, alert := range alerts {
			if alert.Status != StatusFiring || alert.LastNotifiedAt == nil {
				continue
			}
			if now.Sub(*alert.LastNotifiedAt) < l.cfg.RepeatInterval {
				continue
			}
			if silenceMatches(silences, alert) {
				continue
			}
			if !l.allow(now) {
				break
			}
			event := alert.Event
			event.SentAt = now
			if l.cfg.Templates != nil {
				rendered, renderErr := l.cfg.Templates.Apply(event)
				if renderErr != nil {
					errs = append(errs, renderErr)
					continue
				}
				event = rendered
			}
			if err := l.next.Notify(ctx, event); err != nil {
				errs = append(errs, err)
				continue
			}
			alert.LastNotifiedAt = &now
			alert.NotifyCount++
			alert.UpdatedAt = now
			alert.Event = event
			if err := l.store.PutAlert(ctx, alert); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if err := l.store.DeleteExpiredSilences(ctx, now); err != nil {
		errs = append(errs, err)
	}
	if l.cfg.Retention > 0 {
		if err := l.store.PruneAlerts(ctx, now.Add(-l.cfg.Retention)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Close implements Channel by draining the wrapped notifier when it supports
// graceful shutdown.
func (l *Lifecycle) Close(ctx context.Context) error {
	if l == nil {
		return nil
	}
	if channel, ok := l.next.(Channel); ok {
		return channel.Close(ctx)
	}
	return nil
}

func (l *Lifecycle) resolve(ctx context.Context, alert Alert, reason string, now time.Time, silent bool) error {
	if silent {
		return l.markResolved(ctx, alert, reason, now)
	}
	recovery := recoveryEvent(alert, reason, now)
	if l.cfg.Templates != nil {
		rendered, renderErr := l.cfg.Templates.Apply(recovery)
		if renderErr != nil {
			return renderErr
		}
		recovery = rendered
	}
	if l.next == nil {
		return l.markResolved(ctx, alert, reason, now)
	}
	if !l.allow(now) {
		return ErrThrottled
	}
	if err := l.next.Notify(ctx, recovery); err != nil {
		alert.UpdatedAt = now
		if putErr := l.store.PutAlert(ctx, alert); putErr != nil {
			return errors.Join(err, putErr)
		}
		return err
	}
	Trace(ctx, recovery)
	return l.markResolved(ctx, alert, reason, now)
}

func (l *Lifecycle) markResolved(ctx context.Context, alert Alert, reason string, now time.Time) error {
	alert.Status = StatusResolved
	alert.ResolvedAt = &now
	alert.ResolveReason = strings.TrimSpace(reason)
	alert.UpdatedAt = now
	return l.store.PutAlert(ctx, alert)
}

func (l *Lifecycle) silenced(ctx context.Context, alert Alert, now time.Time) (bool, error) {
	silences, err := l.store.ListSilences(ctx, now)
	if err != nil {
		return false, err
	}
	return silenceMatches(silences, alert), nil
}

func silenceMatches(silences []Silence, alert Alert) bool {
	for _, silence := range silences {
		if silence.Match.Matches(alert) {
			return true
		}
	}
	return false
}

func (l *Lifecycle) allow(now time.Time) bool {
	if l.cfg.MaxPerInterval <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.windowStart.IsZero() || now.Sub(l.windowStart) >= l.cfg.ThrottleInterval {
		l.windowStart = now
		l.windowCount = 0
	}
	if l.windowCount >= l.cfg.MaxPerInterval {
		return false
	}
	l.windowCount++
	return true
}

func isRecoveryType(eventType string) bool {
	return eventType == EventExpiryRecovered || eventType == EventRenewalRecovered
}

func recoveryEvent(alert Alert, reason string, now time.Time) Event {
	event := Event{
		Schema:        Schema,
		SentAt:        now,
		CertificateID: alert.CertificateID,
		PrimaryDomain: alert.PrimaryDomain,
		Rule:          alert.Rule,
		Severity:      SeverityInfo,
	}
	switch alert.Type {
	case EventRenewalFailed:
		event.Type = EventRenewalRecovered
		event.Title = "certwarden renewal recovered: " + alert.PrimaryDomain
		event.Message = fmt.Sprintf("renewal for %s (%s) recovered: %s", alert.PrimaryDomain, alert.CertificateID, reason)
		event.RenewalID = alert.Event.RenewalID
		event.Trigger = alert.Event.Trigger
		event.NotAfter = alert.Event.NotAfter
		event.DaysLeft = alert.Event.DaysLeft
	default:
		event.Type = EventExpiryRecovered
		event.Title = "certificate recovered: " + alert.PrimaryDomain
		event.Message = fmt.Sprintf("certificate %s (%s) no longer matches rule %s: %s", alert.PrimaryDomain, alert.CertificateID, alert.Rule, reason)
		event.NotAfter = alert.Event.NotAfter
		event.DaysLeft = alert.Event.DaysLeft
	}
	return event
}

func severityRank(severity string) int {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case SeverityCritical, "error":
		return 3
	case SeverityWarning:
		return 2
	case SeverityInfo:
		return 1
	default:
		return 0
	}
}

func newSilenceID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("sil_%d", time.Now().UnixNano())
	}
	return "sil_" + hex.EncodeToString(raw[:])
}
