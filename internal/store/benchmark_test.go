package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func benchmarkStore(b *testing.B) *SQLiteStore {
	b.Helper()
	s, err := Open(filepath.Join(b.TempDir(), "benchmark.db"))
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	b.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(context.Background()); err != nil {
		b.Fatalf("Migrate: %v", err)
	}
	return s
}

// seedBenchmarkCertificates inserts n complete certificate rows and a current
// version for each. The data is inserted transactionally: benchmark timings
// should measure the query under test, not fixture setup.
func seedBenchmarkCertificates(b *testing.B, s *SQLiteStore, n int, withRenewals bool) {
	b.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		b.Fatalf("begin seed: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	certStmt, err := tx.PrepareContext(ctx, `INSERT INTO certificates
		(id, primary_domain, key_type, issuer, serial, fingerprint_sha256, not_before, not_after,
		 status, current_version, order_id, created_at, updated_at, revoked_at)
		VALUES (?, ?, 'ecdsa-p256', 'bench', ?, ?, ?, ?, 'active', 1, NULL, ?, ?, NULL)`)
	if err != nil {
		b.Fatalf("prepare certificates: %v", err)
	}
	defer certStmt.Close()
	nameStmt, err := tx.PrepareContext(ctx, `INSERT INTO certificate_names(certificate_id, name, is_wildcard) VALUES (?, ?, 0)`)
	if err != nil {
		b.Fatalf("prepare names: %v", err)
	}
	defer nameStmt.Close()
	versionStmt, err := tx.PrepareContext(ctx, `INSERT INTO certificate_versions
		(id, certificate_id, version, cert_pem_path, chain_pem_path, fullchain_pem_path, privkey_enc_path,
		 key_wrap, serial, fingerprint_sha256, not_before, not_after, issued_at, order_id, is_current, created_at)
		VALUES (?, ?, 1, ?, ?, ?, ?, 'aes-256-gcm:v1', ?, ?, ?, ?, ?, NULL, 1, ?)`)
	if err != nil {
		b.Fatalf("prepare versions: %v", err)
	}
	defer versionStmt.Close()

	renewalExec, err := tx.PrepareContext(ctx, `INSERT INTO renewals
		(id, certificate_id, trigger, status, scheduled_at, started_at, finished_at, error, created_at)
		VALUES (?, ?, 'scheduler', 'scheduled', ?, NULL, NULL, '', ?)`)
	if err != nil {
		b.Fatalf("prepare renewals: %v", err)
	}
	defer renewalExec.Close()

	for i := 0; i < n; i++ {
		id := fmt.Sprintf("cert_%020d", i)
		domain := fmt.Sprintf("bench-%06d.example.com", i)
		serial := fmt.Sprintf("%X", i+1)
		fingerprint := fmt.Sprintf("%064x", i+1)
		// Every certificate is inside a 30-day renewal window.
		notBefore := now.Add(-80 * 24 * time.Hour)
		notAfter := now.Add(time.Duration(i%1440) * time.Minute)
		issued := now.Add(-80 * 24 * time.Hour)
		if _, err := certStmt.ExecContext(ctx, id, domain, serial, fingerprint, formatTime(notBefore), formatTime(notAfter), formatTime(now), formatTime(now)); err != nil {
			b.Fatalf("insert certificate %d: %v", i, err)
		}
		if _, err := nameStmt.ExecContext(ctx, id, domain); err != nil {
			b.Fatalf("insert name %d: %v", i, err)
		}
		dir := filepath.Join("/bench/data/certs", id, "1")
		if _, err := versionStmt.ExecContext(ctx,
			"cv_"+id, id, filepath.Join(dir, "cert.pem"), filepath.Join(dir, "chain.pem"),
			filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem.enc"),
			serial, fingerprint, formatTime(notBefore), formatTime(notAfter), formatTime(issued), formatTime(now),
		); err != nil {
			b.Fatalf("insert version %d: %v", i, err)
		}
		if withRenewals {
			if _, err := renewalExec.ExecContext(ctx, "ren_"+id, id, formatTime(now.Add(-time.Hour)), formatTime(now)); err != nil {
				b.Fatalf("insert renewal %d: %v", i, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit seed: %v", err)
	}
}

func BenchmarkStoreListExpiring(b *testing.B) {
	for _, size := range []int{1_000, 10_000, 50_000} {
		b.Run(fmt.Sprintf("certs=%d", size), func(b *testing.B) {
			s := benchmarkStore(b)
			seedBenchmarkCertificates(b, s, size, false)
			ctx := context.Background()
			before := time.Now().UTC().Add(30 * 24 * time.Hour)
			// Warm up once so a post-seed WAL checkpoint is not amortised into
			// the measured query.
			if _, err := s.ListExpiring(ctx, before); err != nil {
				b.Fatalf("warm-up ListExpiring: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				certs, err := s.ListExpiring(ctx, before)
				if err != nil {
					b.Fatalf("ListExpiring: %v", err)
				}
				if len(certs) != size {
					b.Fatalf("ListExpiring returned %d certificates, want %d", len(certs), size)
				}
			}
		})
	}
}

func BenchmarkStoreListDueRenewals(b *testing.B) {
	for _, size := range []int{1_000, 10_000, 50_000} {
		b.Run(fmt.Sprintf("due=%d", size), func(b *testing.B) {
			s := benchmarkStore(b)
			seedBenchmarkCertificates(b, s, size, true)
			ctx := context.Background()
			now := time.Now().UTC()
			if _, err := s.ListDueRenewals(ctx, now, 100); err != nil {
				b.Fatalf("warm-up ListDueRenewals: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				renewals, err := s.ListDueRenewals(ctx, now, 100)
				if err != nil {
					b.Fatalf("ListDueRenewals: %v", err)
				}
				if len(renewals) != 100 {
					b.Fatalf("ListDueRenewals returned %d renewals, want 100", len(renewals))
				}
			}
		})
	}
}

func BenchmarkStoreGetCertificate(b *testing.B) {
	const size = 50_000
	s := benchmarkStore(b)
	seedBenchmarkCertificates(b, s, size, false)
	ids := make([]string, size)
	for i := range ids {
		ids[i] = fmt.Sprintf("cert_%020d", i)
	}
	ctx := context.Background()
	if _, err := s.GetCertificate(ctx, ids[0]); err != nil {
		b.Fatalf("warm-up GetCertificate: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cert, err := s.GetCertificate(ctx, ids[i%size])
		if err != nil {
			b.Fatalf("GetCertificate: %v", err)
		}
		if cert.ID == "" {
			b.Fatal("GetCertificate returned an empty certificate")
		}
	}
}

// BenchmarkStoreSaveCertificateVersion measures the SQLite transaction cost of
// creating one logical certificate plus its first immutable version. File I/O
// and private-key encryption are measured separately by the renewal benchmark.
func BenchmarkStoreSaveCertificateVersion(b *testing.B) {
	s := benchmarkStore(b)
	ctx := context.Background()
	now := time.Now().UTC()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("cert_bench_%012d", i)
		domain := fmt.Sprintf("save-%08d.example.com", i)
		serial := fmt.Sprintf("%X", i+1)
		fingerprint := fmt.Sprintf("%064x", i+1)
		cert := &model.Certificate{
			ID:                id,
			PrimaryDomain:     domain,
			KeyType:           protocol.KeyTypeECDSAP256,
			Issuer:            "bench",
			Status:            model.CertificateActive,
			Serial:            serial,
			FingerprintSHA256: fingerprint,
			NotBefore:         now,
			NotAfter:          now.Add(90 * 24 * time.Hour),
			CreatedAt:         now,
		}
		version := &model.CertificateVersion{
			CertificateID:     id,
			Version:           1,
			CertPEMPath:       "/bench/cert.pem",
			ChainPEMPath:      "/bench/chain.pem",
			FullchainPEMPath:  "/bench/fullchain.pem",
			PrivKeyEncPath:    "/bench/privkey.pem.enc",
			KeyWrap:           "aes-256-gcm:v1",
			Serial:            serial,
			FingerprintSHA256: fingerprint,
			NotBefore:         now,
			NotAfter:          now.Add(90 * 24 * time.Hour),
			IssuedAt:          now,
			IsCurrent:         true,
			CreatedAt:         now,
		}
		if _, err := s.SaveCertificateVersion(ctx, CertificateVersionInput{
			Certificate: cert,
			Names:       []string{domain},
			Version:     version,
		}); err != nil {
			b.Fatalf("SaveCertificateVersion: %v", err)
		}
	}
}
