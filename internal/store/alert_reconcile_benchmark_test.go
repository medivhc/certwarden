package store_test

// Alert expiry reconciliation benchmarks (P39).
//
// ReconcileExpiry runs on every scheduler tick. It lists all firing expiry
// alerts, groups them by certificate, and resolves rows that no longer match
// the active tier. This benchmark seeds one to three firing tiers per
// certificate against the real SQLite store and measures one pass:
//
//   steady: only the active "7d" tier exists, so the pass reads and groups
//           rows without writing (the common scheduler-tick case).
//   kept: every certificate still matches the "7d" tier, so the "30d" and
//         "1d" rows are resolved silently (two writes per certificate).
//   left: no certificate is in the expiry window, so the first row per
//         certificate emits a recovery event and every row is resolved
//         (three writes per certificate).
//
// Each iteration creates a fresh store so -count and arbitrary -benchtime
// values measure independent passes. Setup is excluded from the timer:
//
//	go test ./internal/store -run '^$' -bench BenchmarkAlertReconcileExpiry \
//	  -benchtime=1x -count=3

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/store"
)

func BenchmarkAlertReconcileExpiry(b *testing.B) {
	for _, certs := range []int{100, 500, 1000} {
		for _, scenario := range []string{"steady", "kept", "left"} {
			b.Run(fmt.Sprintf("%s/certs=%d", scenario, certs), func(b *testing.B) {
				benchmarkReconcileExpiry(b, certs, scenario)
			})
		}
	}
}

func benchmarkReconcileExpiry(b *testing.B, certs int, scenario string) {
	b.Helper()
	ctx := context.Background()
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		b.StopTimer()
		st, err := store.Open(filepath.Join(b.TempDir(), "reconcile.db"))
		if err != nil {
			b.Fatalf("store.Open: %v", err)
		}
		if err := st.Migrate(ctx); err != nil {
			b.Fatalf("Migrate: %v", err)
		}
		lifecycle, err := alerts.NewLifecycle(st, discardNotifier{}, alerts.LifecycleConfig{
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if err != nil {
			b.Fatalf("NewLifecycle: %v", err)
		}
		active := seedReconcileAlerts(ctx, b, st, certs, scenario, iter)
		b.StartTimer()

		if err := lifecycle.ReconcileExpiry(ctx, active); err != nil {
			b.Fatalf("ReconcileExpiry: %v", err)
		}

		b.StopTimer()
		if err := st.Close(); err != nil {
			b.Fatalf("Close: %v", err)
		}
	}
}

func seedReconcileAlerts(ctx context.Context, b *testing.B, st *store.SQLiteStore, certs int, scenario string, iter int) map[string]string {
	b.Helper()
	now := time.Now().UTC()
	rules := []struct {
		name     string
		severity string
	}{
		{"30d", alerts.SeverityWarning},
		{"7d", alerts.SeverityWarning},
		{"1d", alerts.SeverityCritical},
	}
	if scenario == "steady" {
		rules = rules[1:2]
	}
	active := make(map[string]string, certs)
	for i := 0; i < certs; i++ {
		certID := fmt.Sprintf("reconcile-%s-%d-%d", scenario, iter, i)
		if scenario == "steady" || scenario == "kept" {
			active[certID] = "7d"
		}
		for _, rule := range rules {
			event := alerts.Event{
				Schema:        alerts.Schema,
				Type:          alerts.EventExpiryWarning,
				Severity:      rule.severity,
				SentAt:        now,
				CertificateID: certID,
				PrimaryDomain: certID + ".example",
				Rule:          rule.name,
			}
			record := alerts.Alert{
				Key:           alerts.AlertKey(event),
				Type:          event.Type,
				CertificateID: certID,
				Rule:          rule.name,
				PrimaryDomain: event.PrimaryDomain,
				Severity:      rule.severity,
				Status:        alerts.StatusFiring,
				FirstSeenAt:   now,
				LastSeenAt:    now,
				UpdatedAt:     now,
				Event:         event,
			}
			if err := st.PutAlert(ctx, record); err != nil {
				b.Fatalf("seed PutAlert: %v", err)
			}
		}
	}
	return active
}
