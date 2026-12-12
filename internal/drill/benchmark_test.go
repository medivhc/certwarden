package drill

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/renewal"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// seedRotationCertificates writes n complete certificate rows without touching
// the filesystem. The measured rotation path still uses the production
// certrepo writer, so per-version fsyncs are included exactly once per
// benchmark iteration instead of being amortised into fixture setup.
func seedRotationCertificates(b *testing.B, st *store.SQLiteStore, dataDir string, n int, now time.Time) []string {
	b.Helper()
	ctx := context.Background()
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		primary := fmt.Sprintf("rotate-%06d.example.com", i)
		names := []string{primary, "www." + primary}
		certID := fmt.Sprintf("cert_%020d", i)
		certDir := filepath.Join(dataDir, "certs", certID, "1")
		serial := fmt.Sprintf("%X", i+1)
		fingerprint := fmt.Sprintf("%064x", i+1)
		cert := &model.Certificate{
			ID:                certID,
			PrimaryDomain:     primary,
			KeyType:           protocol.KeyTypeECDSAP256,
			Issuer:            "bench seed CA",
			Serial:            serial,
			FingerprintSHA256: fingerprint,
			NotBefore:         now.Add(-85 * 24 * time.Hour),
			NotAfter:          now.Add(5 * 24 * time.Hour),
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
			KeyWrap:           cryptox.KeyWrapAESGCM + ":bench",
			Serial:            serial,
			FingerprintSHA256: fingerprint,
			NotBefore:         now.Add(-85 * 24 * time.Hour),
			NotAfter:          now.Add(5 * 24 * time.Hour),
			IssuedAt:          now.Add(-85 * 24 * time.Hour),
			IsCurrent:         true,
			CreatedAt:         now,
		}
		if _, err := st.SaveCertificateVersion(ctx, store.CertificateVersionInput{
			Certificate: cert,
			Names:       names,
			Version:     version,
		}); err != nil {
			b.Fatalf("seed certificate %d: %v", i, err)
		}
		ids[i] = certID
	}
	return ids
}

func newRotationBench(b *testing.B, certs int) (*renewal.Scheduler, *rotationIssuer, []*localCA, []string, *store.SQLiteStore) {
	b.Helper()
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

	cas := make([]*localCA, 0, 3)
	for i := 0; i < 3; i++ {
		ca, err := newLocalCA(fmt.Sprintf("certwarden bench CA %d", i+1))
		if err != nil {
			b.Fatalf("newLocalCA: %v", err)
		}
		cas = append(cas, ca)
	}
	issuer := &rotationIssuer{cas: cas, validity: 90 * 24 * time.Hour}
	scheduler := renewal.NewSchedulerWithOptions(st, issuer, renewal.Options{
		Saver:  repo,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ids := seedRotationCertificates(b, st, dataDir, certs, time.Now().UTC())
	return scheduler, issuer, cas, ids, st
}

// BenchmarkMultiCARotationScale measures a full version rotation for every
// certificate: schedule, local-CA issue, certrepo validation/encryption,
// per-version file fsyncs, SQLite version/current-pointer update, and renewal
// history update. CAs rotate round-robin, matching the p19 rotation drill.
//
// Run with -benchtime=1x: a 1000-certificate batch is deliberately I/O heavy
// because it exercises the durable production write path.
func BenchmarkMultiCARotationScale(b *testing.B) {
	for _, certs := range []int{100, 500, 1000} {
		b.Run(fmt.Sprintf("certs=%d", certs), func(b *testing.B) {
			scheduler, issuer, cas, ids, st := newRotationBench(b, certs)
			ctx := context.Background()
			versions := make([]int, len(ids))
			for i := range versions {
				versions[i] = 1
			}

			b.ReportAllocs()
			b.ResetTimer()
			rotations := 0
			for iter := 0; iter < b.N; iter++ {
				for i, certID := range ids {
					issuer.setPrimary(i + iter + 1)
					r, err := scheduler.Schedule(ctx, certID, model.RenewalTriggerScheduler, time.Time{})
					if err != nil {
						b.Fatalf("Schedule %s: %v", certID, err)
					}
					if err := scheduler.Execute(ctx, r.ID); err != nil {
						b.Fatalf("Execute %s: %v", certID, err)
					}
					cert, err := st.GetCertificate(ctx, certID)
					if err != nil {
						b.Fatalf("GetCertificate %s: %v", certID, err)
					}
					versions[i]++
					if cert.CurrentVersion != versions[i] {
						b.Fatalf("version %s = %d, want %d", certID, cert.CurrentVersion, versions[i])
					}
					used, fallback := issuer.lastIssuance()
					ca := findCA(cas, used)
					if ca == nil {
						b.Fatalf("unknown issuing CA %q", used)
					}
					if fallback {
						b.Fatalf("unexpected fallback to %q", used)
					}
					if cert.Issuer != ca.cert.Subject.String() {
						b.Fatalf("issuer %q != CA %q", cert.Issuer, ca.cert.Subject.String())
					}
					rotations++
				}
			}
			b.StopTimer()
			elapsed := b.Elapsed()
			b.ReportMetric(float64(elapsed.Nanoseconds())/float64(rotations), "ns/rotation")
			b.ReportMetric(float64(rotations)/elapsed.Seconds(), "rotations/s")
			b.ReportMetric(float64(rotations), "rotations")
		})
	}
}
