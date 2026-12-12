package renewal

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// benchIssuer is a deterministic in-process ACME stand-in. Every call
// generates a fresh key and certificate, matching the production contract that
// IssueResult.PrivateKeyPEM is single-use (certrepo wipes it after saving).
type benchIssuer struct{}

func (benchIssuer) Issue(_ context.Context, req acme.IssueRequest) (*acme.IssueResult, error) {
	now := time.Now().UTC()
	return benchIssueResultAt(req.Names, now.Add(-time.Hour), now.Add(90*24*time.Hour))
}

func (benchIssuer) Revoke(context.Context, *model.Certificate, acme.RevocationReason) error {
	return nil
}

func benchIssueResultAt(names []string, notBefore, notAfter time.Time) (*acme.IssueResult, error) {
	if len(names) == 0 {
		return nil, fmt.Errorf("benchmark issuer: no names")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             notBefore.UTC(),
		NotAfter:              notAfter.UTC(),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return &acme.IssueResult{
		CertPEM:       certPEM,
		FullchainPEM:  certPEM,
		PrivateKeyPEM: keyPEM,
		Serial:        serial.Text(16),
		NotBefore:     template.NotBefore,
		NotAfter:      template.NotAfter,
	}, nil
}

// newRenewalBench builds a real SQLite store, certrepo layout, and scheduler
// with certs already persisted.
func newRenewalBench(b *testing.B, certs int) (*Scheduler, *store.SQLiteStore, []string) {
	b.Helper()
	st, repo, ids := newRenewalRepo(b, certs)
	s := NewSchedulerWithOptions(st, benchIssuer{}, Options{
		Saver:  repo,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return s, st, ids
}

// newRenewalRepo seeds a real SQLite store and certrepo layout. Setup writes
// rows directly instead of going through certrepo so per-file fsync costs do
// not inflate fixture creation; the measured renewal path still uses the
// production certrepo writer.
func newRenewalRepo(tb testing.TB, certs int) (*store.SQLiteStore, *certrepo.Service, []string) {
	tb.Helper()
	dir := tb.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		tb.Fatalf("store.Open: %v", err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		tb.Fatalf("Migrate: %v", err)
	}
	master := &cryptox.MasterKey{ID: cryptox.DefaultMasterKeyID}
	master.Key[0] = 1
	dataDir := filepath.Join(dir, "data")
	repo := certrepo.NewService(st, master, dataDir)

	ctx := context.Background()
	now := time.Now().UTC()
	ids := make([]string, certs)
	for i := 0; i < certs; i++ {
		primary := fmt.Sprintf("bench-%06d.example.com", i)
		names := []string{primary, "www." + primary}
		// Seed certificates inside the 30-day renewal window so the scan path
		// has real work; renewed versions are issued healthy (90 days).
		notBefore := now.Add(-85 * 24 * time.Hour)
		notAfter := now.Add(5 * 24 * time.Hour)
		certID := fmt.Sprintf("cert_%020d", i)
		certDir := filepath.Join(dataDir, "certs", certID, "1")
		serial := fmt.Sprintf("%X", i+1)
		fingerprint := fmt.Sprintf("%064x", i+1)
		cert := &model.Certificate{
			ID:                certID,
			PrimaryDomain:     primary,
			KeyType:           protocol.KeyTypeECDSAP256,
			Issuer:            "benchmark",
			Serial:            serial,
			FingerprintSHA256: fingerprint,
			NotBefore:         notBefore,
			NotAfter:          notAfter,
			Status:            model.CertificateActive,
			CreatedAt:         now,
		}
		version := &model.CertificateVersion{
			CertificateID:     certID,
			Version:           1,
			CertPEMPath:       filepath.Join(certDir, "cert.pem"),
			ChainPEMPath:      filepath.Join(certDir, "chain.pem"),
			FullchainPEMPath:  filepath.Join(certDir, "fullchain.pem"),
			PrivKeyEncPath:    filepath.Join(certDir, "privkey.pem.enc"),
			KeyWrap:           cryptox.KeyWrapAESGCM + ":" + master.ID,
			Serial:            serial,
			FingerprintSHA256: fingerprint,
			NotBefore:         notBefore,
			NotAfter:          notAfter,
			IssuedAt:          notBefore,
			IsCurrent:         true,
			CreatedAt:         now,
		}
		if _, err := st.SaveCertificateVersion(ctx, store.CertificateVersionInput{
			Certificate: cert,
			Names:       names,
			Version:     version,
		}); err != nil {
			tb.Fatalf("SaveCertificateVersion: %v", err)
		}
		ids[i] = certID
	}
	return st, repo, ids
}

// BenchmarkConcurrentRenewal measures end-to-end local renewal throughput:
// schedule a due renewal, issue a replacement certificate, encrypt the private
// key, persist a new immutable version, and update the renewal row. ACME
// network latency is excluded by the in-process issuer.
func BenchmarkConcurrentRenewal(b *testing.B) {
	for _, workers := range []int{1, 4, 8, 16} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			// The pool is larger than the maximum number of in-flight workers,
			// so one certificate never has two concurrent renewals (which the
			// production partial unique index would reject).
			const pool = 256
			s, _, ids := newRenewalBench(b, pool)

			ctx := context.Background()
			var next int64 = -1
			errCh := make(chan error, workers)
			var wg sync.WaitGroup

			b.ReportAllocs()
			b.ResetTimer()
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func(worker int) {
					defer wg.Done()
					for {
						i := int(atomic.AddInt64(&next, 1))
						if i >= b.N {
							return
						}
						certID := ids[i%len(ids)]
						r, err := s.Schedule(ctx, certID, model.RenewalTriggerScheduler, time.Time{})
						if err != nil {
							errCh <- fmt.Errorf("worker %d schedule: %w", worker, err)
							return
						}
						if err := s.Execute(ctx, r.ID); err != nil {
							errCh <- fmt.Errorf("worker %d execute: %w", worker, err)
							return
						}
					}
				}(w)
			}
			wg.Wait()
			b.StopTimer()
			close(errCh)
			for err := range errCh {
				b.Fatal(err)
			}
			if elapsed := b.Elapsed().Seconds(); elapsed > 0 {
				b.ReportMetric(float64(b.N)/elapsed, "renewals/s")
			}
		})
	}
}

// BenchmarkBatchRenewal100 measures one batch of 100 due renewals through the
// production scheduler path: schedule every certificate, then ProcessDue
// executes the bounded worker pool (list due, issue, persist, update).
// Each iteration is one full 100-certificate batch; the benchmark reports
// batch time, per-renewal time, and aggregate throughput.
func BenchmarkBatchRenewal100(b *testing.B) {
	const batch = 100
	scheduler, _, ids := newRenewalBench(b, batch)
	ctx := context.Background()
	now := time.Now().UTC()

	b.ReportAllocs()
	b.ResetTimer()
	processed := 0
	for iter := 0; iter < b.N; iter++ {
		for _, certID := range ids {
			// Schedule slightly in the past so ProcessDue's due-time filter
			// observes the rows created in this iteration.
			if _, err := scheduler.Schedule(ctx, certID, model.RenewalTriggerScheduler, now.Add(-time.Minute)); err != nil {
				b.Fatalf("Schedule %s: %v", certID, err)
			}
		}
		if err := scheduler.ProcessDue(ctx, now); err != nil {
			b.Fatalf("ProcessDue: %v", err)
		}
		processed += batch
	}
	b.StopTimer()
	elapsed := b.Elapsed()
	b.ReportMetric(float64(elapsed.Nanoseconds())/float64(processed), "ns/renewal")
	b.ReportMetric(float64(processed)/elapsed.Seconds(), "renewals/s")
	b.ReportMetric(float64(processed), "renewals")
}

// BenchmarkBatchRenewalScale runs the same 100-certificate due batch through
// the production ProcessDue path at several renewal.concurrency values. This
// complements BenchmarkConcurrentRenewal, which drives Schedule/Execute from
// its own goroutines: here the worker pool, due-row query, error aggregation,
// and shutdown handling inside the scheduler are all measured. Each iteration
// is one full batch, matching the per-tick limit of 100.
func BenchmarkBatchRenewalScale(b *testing.B) {
	const batch = 100
	for _, workers := range []int{1, 4, 8, 16, 32} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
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
					// Schedule slightly in the past so ProcessDue's due-time
					// filter observes the rows created in this iteration.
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

// BenchmarkSchedulerTick measures the scan phase over an already-large store.
// Every certificate is inside the renewal window; the first Tick enqueues one
// renewal per certificate and later ticks hit the idempotent active-renewal
// lookup.
func BenchmarkSchedulerTick(b *testing.B) {
	for _, size := range []int{1_000, 5_000} {
		b.Run(fmt.Sprintf("certs=%d", size), func(b *testing.B) {
			s, _, _ := newRenewalBench(b, size)
			ctx := context.Background()
			now := time.Now().UTC()
			// The first tick enqueues one renewal per certificate. Warm up so
			// the benchmark reports the steady-state scan, where active
			// renewals already exist and Schedule is idempotent.
			if err := s.Tick(ctx, now); err != nil {
				b.Fatalf("warm-up Tick: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.Tick(ctx, now); err != nil {
					b.Fatalf("Tick: %v", err)
				}
			}
		})
	}
}
