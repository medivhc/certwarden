package renewal

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/model"
)

// benchmarkPercentiles returns p50/p95/p99 using nearest-rank over an
// ascending sample slice.
func benchmarkPercentiles(sorted []time.Duration) (p50, p95, p99 time.Duration) {
	if len(sorted) == 0 {
		return 0, 0, 0
	}
	at := func(p int) time.Duration {
		rank := (p*len(sorted) + 99) / 100 // ceil(p/100 * n)
		if rank < 1 {
			rank = 1
		}
		if rank > len(sorted) {
			rank = len(sorted)
		}
		return sorted[rank-1]
	}
	return at(50), at(95), at(99)
}

// BenchmarkRenewalStorm simulates a renewal storm: a large certificate pool
// becomes due at once and external workers drive Schedule + Execute for every
// certificate. Unlike BenchmarkConcurrentRenewal (fixed 256-certificate pool,
// throughput-oriented), this benchmark measures how long one full burst of
// certs=... takes and reports per-renewal tail latency.
//
// It intentionally drives Execute directly, so the burst size is not capped by
// ProcessDue's 100-row batch. Run with -benchtime=1x.
func BenchmarkRenewalStorm(b *testing.B) {
	cases := []struct {
		certs   int
		workers int
	}{
		{500, 16},
		{500, 32},
		{500, 64},
		{1000, 32},
		{1000, 64},
	}
	for _, tc := range cases {
		b.Run(fmt.Sprintf("certs=%d/workers=%d", tc.certs, tc.workers), func(b *testing.B) {
			st, repo, ids := newRenewalRepo(b, tc.certs)
			s := NewSchedulerWithOptions(st, benchIssuer{}, Options{
				Saver:  repo,
				Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			})
			ctx := context.Background()

			var next atomic.Int64
			samples := make([]time.Duration, 0, tc.certs*b.N)
			errs := make(chan error, tc.workers)

			b.ReportAllocs()
			b.ResetTimer()
			for iter := 0; iter < b.N; iter++ {
				next.Store(-1)
				iterSamples := make([]time.Duration, tc.certs)
				var wg sync.WaitGroup
				for w := 0; w < tc.workers; w++ {
					wg.Add(1)
					go func(worker int) {
						defer wg.Done()
						for {
							i := int(next.Add(1))
							if i >= len(ids) {
								return
							}
							start := time.Now()
							r, err := s.Schedule(ctx, ids[i], model.RenewalTriggerScheduler, time.Time{})
							if err == nil {
								err = s.Execute(ctx, r.ID)
							}
							iterSamples[i] = time.Since(start)
							if err != nil {
								errs <- fmt.Errorf("worker %d cert %s: %w", worker, ids[i], err)
								return
							}
						}
					}(w)
				}
				wg.Wait()
				samples = append(samples, iterSamples...)
			}
			b.StopTimer()
			close(errs)
			for err := range errs {
				b.Fatal(err)
			}

			elapsed := b.Elapsed()
			sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
			p50, p95, p99 := benchmarkPercentiles(samples)
			b.ReportMetric(float64(elapsed.Nanoseconds())/float64(len(samples)), "ns/renewal")
			b.ReportMetric(float64(len(samples))/elapsed.Seconds(), "renewals/s")
			b.ReportMetric(float64(p50.Microseconds())/1000, "p50-ms")
			b.ReportMetric(float64(p95.Microseconds())/1000, "p95-ms")
			b.ReportMetric(float64(p99.Microseconds())/1000, "p99-ms")
		})
	}
}

// BenchmarkBatchRenewalHighConcurrency extends the production ProcessDue path
// to the scheduler's maximum supported concurrency. One iteration is one
// 100-certificate due batch (the store limit per ProcessDue call).
func BenchmarkBatchRenewalHighConcurrency(b *testing.B) {
	for _, workers := range []int{8, 16, 32, 64} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			const batch = 100
			st, repo, ids := newRenewalRepo(b, batch)
			s := NewSchedulerWithOptions(st, benchIssuer{}, Options{
				Saver:       repo,
				Concurrency: workers,
				Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
			})
			ctx := context.Background()
			now := time.Now().UTC()

			b.ReportAllocs()
			b.ResetTimer()
			processed := 0
			for iter := 0; iter < b.N; iter++ {
				for _, certID := range ids {
					if _, err := s.Schedule(ctx, certID, model.RenewalTriggerScheduler, now.Add(-time.Minute)); err != nil {
						b.Fatalf("Schedule %s: %v", certID, err)
					}
				}
				if err := s.ProcessDue(ctx, now); err != nil {
					b.Fatalf("ProcessDue: %v", err)
				}
				processed += batch
			}
			b.StopTimer()
			elapsed := b.Elapsed()
			b.ReportMetric(float64(elapsed.Nanoseconds())/float64(processed), "ns/renewal")
			b.ReportMetric(float64(processed)/elapsed.Seconds(), "renewals/s")
			b.ReportMetric(float64(processed), "renewals")
		})
	}
}
