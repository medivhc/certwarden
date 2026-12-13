package store_test

// Alert lifecycle API benchmarks (P33).
//
// The benchmark drives the public alerts.Lifecycle methods against the real
// SQLite StateStore so the numbers include the production persistence path
// (WAL, synchronous=NORMAL, MaxOpenConns(1)) rather than an in-memory fake.
//
// Each sub-benchmark is one batch: `workers` goroutines each run `opsPerWorker`
// operations with unique keys. Latencies are measured per operation, so the
// reported p50/p95 include queueing behind the single SQLite writer. Run with
// -benchtime=1x so one iteration is exactly one batch:
//
//	go test ./internal/store -run '^$' -bench BenchmarkAlertLifecycleSQLite \
//	  -benchtime=1x -count=3
//
// Create = Notify (firing alert), ack = Acknowledge, silence = Silence,
// resolve = Resolve. ack/resolve alerts are seeded with PutAlert before the
// timer starts so the numbers reflect only the lifecycle call itself.

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/store"
)

const (
	alertBenchWorkers      = 50
	alertBenchMaxWorkers   = 500
	alertBenchOpsPerWorker = 10
)

type discardNotifier struct{}

func (discardNotifier) Notify(context.Context, alerts.Event) error { return nil }

func BenchmarkAlertLifecycleSQLite(b *testing.B) {
	for _, workers := range []int{alertBenchWorkers, alertBenchMaxWorkers} {
		for _, op := range []string{"create", "ack", "silence", "resolve"} {
			b.Run(fmt.Sprintf("%s/c%d", op, workers), func(b *testing.B) {
				runAlertLifecycleBench(b, op, workers)
			})
		}
	}
}

func runAlertLifecycleBench(b *testing.B, op string, workers int) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(b.TempDir(), "alerts.db"))
	if err != nil {
		b.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		b.Fatalf("Migrate: %v", err)
	}

	lifecycle, err := alerts.NewLifecycle(st, discardNotifier{}, alerts.LifecycleConfig{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		b.Fatalf("NewLifecycle: %v", err)
	}

	perBatch := workers * alertBenchOpsPerWorker
	keys := make([]string, b.N*perBatch)
	certIDs := make([]string, len(keys))
	for i := range keys {
		certIDs[i] = fmt.Sprintf("bench-cert-%s-%d", op, i)
		keys[i] = alerts.AlertKey(alerts.Event{
			Type:          alerts.EventExpiryWarning,
			CertificateID: certIDs[i],
			Rule:          "30d",
		})
	}

	// ack/resolve need an existing firing alert; seed before the timed batch.
	if op == "ack" || op == "resolve" {
		now := time.Now().UTC()
		for i, key := range keys {
			record := alerts.Alert{
				Key:           key,
				Type:          alerts.EventExpiryWarning,
				CertificateID: certIDs[i],
				Rule:          "30d",
				PrimaryDomain: certIDs[i] + ".example",
				Severity:      alerts.SeverityWarning,
				Status:        alerts.StatusFiring,
				FirstSeenAt:   now,
				LastSeenAt:    now,
				UpdatedAt:     now,
				Event: alerts.Event{
					Schema:        alerts.Schema,
					Type:          alerts.EventExpiryWarning,
					Severity:      alerts.SeverityWarning,
					SentAt:        now,
					CertificateID: certIDs[i],
					Rule:          "30d",
				},
			}
			if err := st.PutAlert(ctx, record); err != nil {
				b.Fatalf("seed PutAlert: %v", err)
			}
		}
	}

	until := time.Now().UTC().Add(time.Hour)
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		samples := make([][]time.Duration, workers)
		errs := make([]error, workers)
		base := iter * perBatch

		start := time.Now()
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				local := make([]time.Duration, 0, alertBenchOpsPerWorker)
				for j := 0; j < alertBenchOpsPerWorker; j++ {
					idx := base + w*alertBenchOpsPerWorker + j
					t0 := time.Now()
					var err error
					switch op {
					case "create":
						err = lifecycle.Notify(ctx, expiryEvent(certIDs[idx]))
					case "ack":
						_, err = lifecycle.Acknowledge(ctx, alerts.Match{Key: keys[idx]}, "oncall", "bench")
					case "silence":
						_, err = lifecycle.Silence(ctx, alerts.Match{CertificateID: certIDs[idx]}, until, "oncall", "bench")
					case "resolve":
						_, err = lifecycle.Resolve(ctx, alerts.Match{Key: keys[idx]}, "bench")
					default:
						err = fmt.Errorf("unknown op %q", op)
					}
					local = append(local, time.Since(t0))
					if err != nil && errs[w] == nil {
						errs[w] = err
					}
				}
				samples[w] = local
			}(w)
		}
		wg.Wait()
		elapsed := time.Since(start)

		for _, err := range errs {
			if err != nil {
				b.Fatalf("%s: %v", op, err)
			}
		}
		all := make([]time.Duration, 0, perBatch)
		for _, local := range samples {
			all = append(all, local...)
		}
		sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
		b.ReportMetric(micros(percentile(all, 0.50)), "p50_us")
		b.ReportMetric(micros(percentile(all, 0.95)), "p95_us")
		b.ReportMetric(float64(perBatch)/elapsed.Seconds(), "ops/s")
	}
	b.StopTimer()
}

func expiryEvent(certID string) alerts.Event {
	return alerts.Event{
		Type:          alerts.EventExpiryWarning,
		Severity:      alerts.SeverityWarning,
		Title:         "certificate expiring: " + certID,
		Message:       "benchmark event for " + certID,
		CertificateID: certID,
		PrimaryDomain: certID + ".example",
		Rule:          "30d",
	}
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p*float64(len(sorted)))) - 1
	if rank < 0 {
		rank = 0
	}
	if rank >= len(sorted) {
		rank = len(sorted) - 1
	}
	return sorted[rank]
}

func micros(d time.Duration) float64 {
	return float64(d) / float64(time.Microsecond)
}
