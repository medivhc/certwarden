package certrepo

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func benchmarkIssueResult(b *testing.B, names []string) *acme.IssueResult {
	b.Helper()
	result, err := makeIssueResult(names)
	if err != nil {
		b.Fatalf("make issue result: %v", err)
	}
	return result
}

// makeIssueResult generates an in-process issuance result outside testing.B so
// concurrent benchmarks can call it from worker goroutines.
func makeIssueResult(names []string) (*acme.IssueResult, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("GenerateKey: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, fmt.Errorf("serial: %w", err)
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(90 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("CreateCertificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("MarshalPKCS8PrivateKey: %w", err)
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

// BenchmarkSaveIssuedVersion measures the durable write path for one renewed
// certificate: validation, AES-GCM key wrapping, five fsynced files, two
// directory fsyncs, and the SQLite version/current-pointer transaction.
func BenchmarkSaveIssuedVersion(b *testing.B) {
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
	repo := NewService(st, master, filepath.Join(dir, "data"))

	names := []string{"bench.example.com", "www.bench.example.com"}
	meta := IssueMeta{PrimaryDomain: names[0], Names: names, KeyType: protocol.KeyTypeECDSAP256}
	first, err := repo.SaveIssued(context.Background(), benchmarkIssueResult(b, names), meta)
	if err != nil {
		b.Fatalf("seed SaveIssued: %v", err)
	}
	meta.CertificateID = first.ID

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		result := benchmarkIssueResult(b, names)
		if _, err := repo.SaveIssued(context.Background(), result, meta); err != nil {
			b.Fatalf("SaveIssued iteration %d: %v", i, err)
		}
	}
}

// BenchmarkSaveIssuedVersionsSizes contrasts the cost of small and large SAN
// sets, which changes certificate size and the meta.json payload.
func BenchmarkSaveIssuedVersionsSizes(b *testing.B) {
	for _, sans := range []int{1, 100} {
		b.Run(fmt.Sprintf("sans=%d", sans), func(b *testing.B) {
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
			repo := NewService(st, master, filepath.Join(dir, "data"))

			names := make([]string, sans)
			for i := range names {
				names[i] = fmt.Sprintf("host-%03d.bench.example.com", i)
			}
			meta := IssueMeta{PrimaryDomain: names[0], Names: names, KeyType: protocol.KeyTypeECDSAP256}
			first, err := repo.SaveIssued(context.Background(), benchmarkIssueResult(b, names), meta)
			if err != nil {
				b.Fatalf("seed SaveIssued: %v", err)
			}
			meta.CertificateID = first.ID

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				result := benchmarkIssueResult(b, names)
				if _, err := repo.SaveIssued(context.Background(), result, meta); err != nil {
					b.Fatalf("SaveIssued iteration %d: %v", i, err)
				}
			}
		})
	}
}

// BenchmarkConcurrentIssuance100 measures new-certificate issuance when 100
// certificates are issued at once. Each iteration is one 100-certificate batch:
// generate an in-process issuance result, validate it, encrypt the private key,
// write five fsynced files, and insert the certificate/version rows. ACME
// network latency is excluded just like the other local-control-plane
// benchmarks.
//
// Run with -benchtime=1x -count=3: one iteration is already a full batch and
// the benchmark reports aggregate certs/s plus per-certificate time.
func BenchmarkConcurrentIssuance100(b *testing.B) {
	const batch = 100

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
	repo := NewService(st, master, filepath.Join(dir, "data"))

	b.ReportAllocs()
	b.ResetTimer()
	issued := 0
	for iter := 0; iter < b.N; iter++ {
		errCh := make(chan error, batch)
		var wg sync.WaitGroup
		for i := 0; i < batch; i++ {
			wg.Add(1)
			go func(i, iter int) {
				defer wg.Done()
				primary := fmt.Sprintf("issue-%03d-%03d.bench.example.com", iter, i)
				names := []string{primary, "www." + primary}
				result, err := makeIssueResult(names)
				if err != nil {
					errCh <- fmt.Errorf("issue result %d/%d: %w", iter, i, err)
					return
				}
				meta := IssueMeta{
					PrimaryDomain: primary,
					Names:         names,
					KeyType:       protocol.KeyTypeECDSAP256,
				}
				if _, err := repo.SaveIssued(context.Background(), result, meta); err != nil {
					errCh <- fmt.Errorf("SaveIssued %d/%d: %w", iter, i, err)
				}
			}(i, iter)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			b.Fatal(err)
		}
		issued += batch
	}
	b.StopTimer()
	elapsed := b.Elapsed()
	b.ReportMetric(float64(elapsed.Nanoseconds())/float64(issued), "ns/cert")
	b.ReportMetric(float64(issued)/elapsed.Seconds(), "certs/s")
	b.ReportMetric(float64(issued), "certs")
}
