package inventory

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/dashboard"
)

// alertSource layers the durable alert lifecycle onto the existing inventory
// fixture so the p55 projection can be tested without SQLite.
type alertSource struct {
	*fakeSource
	alertRows   []alerts.Alert
	silenceRows []alerts.Silence
	alertErr    error
}

func (s *alertSource) ListAlerts(context.Context, alerts.Match) ([]alerts.Alert, error) {
	if s.alertErr != nil {
		return nil, s.alertErr
	}
	return s.alertRows, nil
}

func (s *alertSource) ListSilences(context.Context, time.Time) ([]alerts.Silence, error) {
	if s.alertErr != nil {
		return nil, s.alertErr
	}
	return s.silenceRows, nil
}

type alertMetrics struct {
	*fakeMetrics
	alertTotals map[string]int
	silences    int
}

func (m *alertMetrics) SetAlertTotal(status string, total int) {
	if m.alertTotals == nil {
		m.alertTotals = make(map[string]int)
	}
	m.alertTotals[status] = total
}

func (m *alertMetrics) SetAlertSilences(total int) { m.silences = total }

// TestRefreshProjectsAlertLifecycle covers the telemetry blind spot where the
// durable alert state had no /metrics representation.
func TestRefreshProjectsAlertLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	base := fixture(now)
	src := &alertSource{
		fakeSource: base,
		alertRows: []alerts.Alert{
			{Key: "a", Status: alerts.StatusFiring},
			{Key: "b", Status: alerts.StatusFiring},
			{Key: "c", Status: alerts.StatusAcknowledged},
		},
		silenceRows: []alerts.Silence{
			{ID: "s1", Match: alerts.Match{CertificateID: "cert_1"}},
		},
	}
	metrics := &alertMetrics{fakeMetrics: &fakeMetrics{
		totals:      map[string]int{},
		expiries:    map[string]float64{},
		states:      map[string]int{},
		agentTotals: map[string]int{},
		agentSeen:   map[string]time.Time{},
	}}

	summary, err := Refresh(context.Background(), src, metrics, now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	want := map[string]int{
		alerts.StatusFiring:       2,
		alerts.StatusAcknowledged: 1,
		alerts.StatusResolved:     0,
	}
	for status, count := range want {
		if got := metrics.alertTotals[status]; got != count {
			t.Errorf("alertTotals[%s] = %d, want %d", status, got, count)
		}
		if got := summary.Alerts[status]; got != count {
			t.Errorf("summary.Alerts[%s] = %d, want %d", status, got, count)
		}
	}
	if metrics.silences != 1 || summary.Silences != 1 {
		t.Fatalf("silences = %d / summary %d, want 1", metrics.silences, summary.Silences)
	}
}

// TestRefreshFailsWhenAlertProjectionFails keeps the inventory refresh
// fail-closed instead of leaving stale alert gauges behind.
func TestRefreshFailsWhenAlertProjectionFails(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	src := &alertSource{fakeSource: fixture(now), alertErr: errors.New("alert store down")}
	metrics := &alertMetrics{fakeMetrics: &fakeMetrics{}}
	if _, err := Refresh(context.Background(), src, metrics, now, dashboard.Thresholds{}); err == nil {
		t.Fatal("Refresh expected alert projection error")
	}
}
