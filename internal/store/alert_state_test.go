package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/store"
)

func openAlertStore(t *testing.T) (*store.SQLiteStore, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "certwarden.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return st, path
}

func TestAlertStateRoundTripAndFilters(t *testing.T) {
	st, _ := openAlertStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	notified := now.Add(-time.Minute)
	alert := alerts.Alert{
		Key:            alerts.AlertKey(alerts.Event{Type: alerts.EventExpiryWarning, CertificateID: "cert_1", Rule: "30d"}),
		Type:           alerts.EventExpiryWarning,
		CertificateID:  "cert_1",
		Rule:           "30d",
		PrimaryDomain:  "example.com",
		Severity:       alerts.SeverityInfo,
		Status:         alerts.StatusAcknowledged,
		FirstSeenAt:    now.Add(-time.Hour),
		LastSeenAt:     now,
		LastNotifiedAt: &notified,
		NotifyCount:    3,
		AckBy:          "oncall",
		AckNote:        "ticket OPS-42",
		AckAt:          &notified,
		UpdatedAt:      now,
		Event: alerts.Event{
			Type:          alerts.EventExpiryWarning,
			CertificateID: "cert_1",
			PrimaryDomain: "example.com",
			DaysLeft:      intPtr(30),
		},
	}
	if err := st.PutAlert(ctx, alert); err != nil {
		t.Fatalf("PutAlert: %v", err)
	}
	loaded, err := st.GetAlert(ctx, alert.Key)
	if err != nil {
		t.Fatalf("GetAlert: %v", err)
	}
	if loaded.Status != alerts.StatusAcknowledged || loaded.AckBy != "oncall" || loaded.NotifyCount != 3 {
		t.Fatalf("loaded = %+v", loaded)
	}
	if loaded.LastNotifiedAt == nil || !loaded.LastNotifiedAt.Equal(notified) || loaded.AckAt == nil {
		t.Fatalf("timestamps = %+v", loaded)
	}
	if loaded.Event.DaysLeft == nil || *loaded.Event.DaysLeft != 30 {
		t.Fatalf("event = %+v", loaded.Event)
	}
	if _, err := st.GetAlert(ctx, "missing"); !errors.Is(err, alerts.ErrAlertNotFound) {
		t.Fatalf("missing GetAlert = %v", err)
	}

	second := alert
	second.Key = alerts.AlertKey(alerts.Event{Type: alerts.EventExpiryWarning, CertificateID: "cert_2", Rule: "30d"})
	second.CertificateID = "cert_2"
	second.PrimaryDomain = "two.example"
	second.Status = alerts.StatusFiring
	second.AckBy = ""
	second.AckAt = nil
	if err := st.PutAlert(ctx, second); err != nil {
		t.Fatalf("PutAlert second: %v", err)
	}
	matches, err := st.ListAlerts(ctx, alerts.Match{CertificateID: "cert_2"})
	if err != nil {
		t.Fatalf("ListAlerts: %v", err)
	}
	if len(matches) != 1 || matches[0].CertificateID != "cert_2" {
		t.Fatalf("matches = %+v", matches)
	}
	byRule, err := st.ListAlerts(ctx, alerts.Match{Rule: "30d"})
	if err != nil || len(byRule) != 2 {
		t.Fatalf("rule matches = %d, %v", len(byRule), err)
	}
	// Upsert replaces instead of duplicating.
	alert.Status = alerts.StatusResolved
	resolved := now
	alert.ResolvedAt = &resolved
	alert.ResolveReason = "renewed"
	if err := st.PutAlert(ctx, alert); err != nil {
		t.Fatalf("PutAlert update: %v", err)
	}
	matches, err = st.ListAlerts(ctx, alerts.Match{Key: alert.Key})
	if err != nil || len(matches) != 1 || matches[0].Status != alerts.StatusResolved {
		t.Fatalf("upsert matches = %+v, %v", matches, err)
	}
}

func TestSilenceLifecyclePersistence(t *testing.T) {
	st, path := openAlertStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	silence := alerts.Silence{
		ID:        "sil_1",
		Match:     alerts.Match{CertificateID: "cert_1", Severity: alerts.SeverityWarning},
		CreatedBy: "oncall",
		Note:      "maintenance",
		CreatedAt: now,
		Until:     now.Add(2 * time.Hour),
	}
	if err := st.PutSilence(ctx, silence); err != nil {
		t.Fatalf("PutSilence: %v", err)
	}
	active, err := st.ListSilences(ctx, now)
	if err != nil || len(active) != 1 {
		t.Fatalf("active silences = %+v, %v", active, err)
	}
	if active[0].Match.CertificateID != "cert_1" || active[0].Note != "maintenance" {
		t.Fatalf("silence = %+v", active[0])
	}
	expired, err := st.ListSilences(ctx, now.Add(3*time.Hour))
	if err != nil || len(expired) != 0 {
		t.Fatalf("expired silences = %+v, %v", expired, err)
	}
	all, err := st.ListSilences(ctx, time.Time{})
	if err != nil || len(all) != 1 {
		t.Fatalf("all silences = %+v, %v", all, err)
	}
	if err := st.DeleteExpiredSilences(ctx, now.Add(3*time.Hour)); err != nil {
		t.Fatalf("DeleteExpiredSilences: %v", err)
	}
	all, err = st.ListSilences(ctx, time.Time{})
	if err != nil || len(all) != 0 {
		t.Fatalf("after expiry = %+v, %v", all, err)
	}

	// A new process (fresh handle) sees the same row.
	if err := st.PutSilence(ctx, silence); err != nil {
		t.Fatalf("PutSilence again: %v", err)
	}
	_ = st.Close()
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if err := reopened.Migrate(ctx); err != nil {
		t.Fatalf("reopen Migrate: %v", err)
	}
	active, err = reopened.ListSilences(ctx, now)
	if err != nil || len(active) != 1 || active[0].ID != "sil_1" {
		t.Fatalf("reopened silences = %+v, %v", active, err)
	}
	if err := reopened.DeleteSilence(ctx, "sil_1"); err != nil {
		t.Fatalf("DeleteSilence: %v", err)
	}
	if err := reopened.DeleteSilence(ctx, "sil_1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second DeleteSilence = %v, want ErrNotFound", err)
	}
}

func TestPruneResolvedAlerts(t *testing.T) {
	st, _ := openAlertStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	makeAlert := func(key, status string, resolvedAt *time.Time) alerts.Alert {
		return alerts.Alert{
			Key:         key,
			Type:        alerts.EventExpiryWarning,
			Status:      status,
			FirstSeenAt: now.Add(-48 * time.Hour),
			LastSeenAt:  now.Add(-24 * time.Hour),
			UpdatedAt:   now.Add(-24 * time.Hour),
			ResolvedAt:  resolvedAt,
			Event:       alerts.Event{Type: alerts.EventExpiryWarning},
		}
	}
	old := now.Add(-30 * 24 * time.Hour)
	fresh := now.Add(-time.Hour)
	rows := []alerts.Alert{
		makeAlert("old_resolved", alerts.StatusResolved, &old),
		makeAlert("fresh_resolved", alerts.StatusResolved, &fresh),
		makeAlert("still_firing", alerts.StatusFiring, nil),
	}
	for _, row := range rows {
		if err := st.PutAlert(ctx, row); err != nil {
			t.Fatalf("PutAlert: %v", err)
		}
	}
	if err := st.PruneAlerts(ctx, now.Add(-7*24*time.Hour)); err != nil {
		t.Fatalf("PruneAlerts: %v", err)
	}
	remaining, err := st.ListAlerts(ctx, alerts.Match{})
	if err != nil {
		t.Fatalf("ListAlerts: %v", err)
	}
	if len(remaining) != 2 {
		t.Fatalf("remaining = %+v", remaining)
	}
	for _, row := range remaining {
		if row.Key == "old_resolved" {
			t.Fatalf("old resolved alert was not pruned: %+v", row)
		}
	}
}

func intPtr(v int) *int { return &v }
