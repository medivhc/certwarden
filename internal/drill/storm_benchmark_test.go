package drill

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/renewal"
	"github.com/medivhc/certwarden/internal/store"
)

// stormIssuer round-robins leaf issuance across the drill CAs and is safe for
// concurrent use. The serial multi-CA rotation benchmark selects a CA per
// certificate explicitly; a storm has no stable order, so round-robin keeps all
// CAs exercised while workers overlap.
type stormIssuer struct {
	cas      []*localCA
	validity time.Duration
	next     atomic.Uint64
}

func (s *stormIssuer) Issue(_ context.Context, req acme.IssueRequest) (*acme.IssueResult, error) {
	if len(s.cas) == 0 {
		return nil, fmt.Errorf("no drill CAs configured")
	}
	n := s.next.Add(1) - 1
	return s.cas[int(n%uint64(len(s.cas)))].issueAt(req.Names, s.validity, time.Now().UTC())
}

func (s *stormIssuer) Revoke(context.Context, *model.Certificate, acme.RevocationReason) error {
	return nil
}

// newRotationStormBench mirrors newRotationBench but swaps in the concurrent
// round-robin issuer. numCAs controls the CA pool size so the same fixture can
// also drive the p26 multi-CA pool comparison.
func newRotationStormBench(b *testing.B, certs, numCAs int) (*renewal.Scheduler, *stormIssuer, []*localCA, []string, *store.SQLiteStore) {
	b.Helper()
	if numCAs < 1 {
		b.Fatalf("numCAs = %d, want >= 1", numCAs)
	}
	dir := b.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		b.Fatalf("store.Open: %v", err)
	}
	b.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		b.Fatalf("Migrate: %v", err)
	}
	master := &cryptox.MasterKey{ID: cryptox.DefaultMasterKeyID}
	master.Key[0] = 1
	dataDir := filepath.Join(dir, "data")
	repo := certrepo.NewService(st, master, dataDir)

	cas := make([]*localCA, 0, numCAs)
	for i := 0; i < numCAs; i++ {
		ca, err := newLocalCA(fmt.Sprintf("certwarden storm CA %d", i+1))
		if err != nil {
			b.Fatalf("newLocalCA: %v", err)
		}
		cas = append(cas, ca)
	}
	issuer := &stormIssuer{cas: cas, validity: 90 * 24 * time.Hour}
	scheduler := renewal.NewSchedulerWithOptions(st, issuer, renewal.Options{
		Saver:  repo,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ids := seedRotationCertificates(b, st, dataDir, certs, time.Now().UTC())
	return scheduler, issuer, cas, ids, st
}

func durationPercentiles(sorted []time.Duration) (p50, p95, p99 time.Duration) {
	if len(sorted) == 0 {
		return 0, 0, 0
	}
	at := func(p int) time.Duration {
		rank := (p*len(sorted) + 99) / 100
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

// benchmarkConcurrentRotation rotates certs certificates over workers
// goroutines across a pool of numCAs local CAs. Every certificate executes the
// production Schedule -> Execute -> version bump path, including certrepo
// validation, private-key wrapping and the durable file writes. One iteration
// processes the whole pool, so run with -benchtime=1x.
func benchmarkConcurrentRotation(b *testing.B, certs, workers, numCAs int) {
	b.Helper()
	scheduler, _, cas, ids, st := newRotationStormBench(b, certs, numCAs)
	ctx := context.Background()
	versions := make([]int, len(ids))
	for i := range versions {
		versions[i] = 1
	}
	caSubjects := make(map[string]struct{}, len(cas))
	for _, ca := range cas {
		caSubjects[ca.cert.Subject.String()] = struct{}{}
	}

	var next atomic.Int64
	samples := make([]time.Duration, 0, certs*b.N)
	errs := make(chan error, workers)

	b.ReportAllocs()
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		next.Store(-1)
		iterSamples := make([]time.Duration, certs)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for {
					i := int(next.Add(1))
					if i >= len(ids) {
						return
					}
					certID := ids[i]
					start := time.Now()
					r, err := scheduler.Schedule(ctx, certID, model.RenewalTriggerScheduler, time.Time{})
					if err == nil {
						err = scheduler.Execute(ctx, r.ID)
					}
					if err == nil {
						cert, getErr := st.GetCertificate(ctx, certID)
						err = getErr
						if err == nil {
							versions[i]++
							if cert.CurrentVersion != versions[i] {
								err = fmt.Errorf("version %s = %d, want %d", certID, cert.CurrentVersion, versions[i])
							} else if _, ok := caSubjects[cert.Issuer]; !ok {
								err = fmt.Errorf("certificate %s issued by unknown CA %q", certID, cert.Issuer)
							}
						}
					}
					iterSamples[i] = time.Since(start)
					if err != nil {
						errs <- fmt.Errorf("worker %d cert %s: %w", worker, certID, err)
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
	p50, p95, p99 := durationPercentiles(samples)
	b.ReportMetric(float64(elapsed.Nanoseconds())/float64(len(samples)), "ns/rotation")
	b.ReportMetric(float64(len(samples))/elapsed.Seconds(), "rotations/s")
	b.ReportMetric(float64(p50.Microseconds())/1000, "p50-ms")
	b.ReportMetric(float64(p95.Microseconds())/1000, "p95-ms")
	b.ReportMetric(float64(p99.Microseconds())/1000, "p99-ms")
}

// BenchmarkRotationStorm simulates a rotation storm: a large pool of
// certificates is rotated concurrently across three local CAs.
func BenchmarkRotationStorm(b *testing.B) {
	cases := []struct {
		certs   int
		workers int
	}{
		{200, 16},
		{500, 32},
		{500, 64},
		{1000, 64},
	}
	for _, tc := range cases {
		b.Run(fmt.Sprintf("certs=%d/workers=%d", tc.certs, tc.workers), func(b *testing.B) {
			benchmarkConcurrentRotation(b, tc.certs, tc.workers, 3)
		})
	}
}
