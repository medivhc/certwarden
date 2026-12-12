package certrepo

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
)

// benchmarkCA is a deterministic-in-shape local CA used only to produce
// realistic leaf+chain bundles for the validation benchmark.
type benchmarkCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newBenchmarkCA(b *testing.B) *benchmarkCA {
	b.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("CA GenerateKey: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		b.Fatalf("CA serial: %v", err)
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "certwarden validation bench CA", Organization: []string{"certwarden bench"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		b.Fatalf("CA CreateCertificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		b.Fatalf("CA ParseCertificate: %v", err)
	}
	return &benchmarkCA{
		cert: cert,
		key:  key,
		pem:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}
}

func (ca *benchmarkCA) issue(b *testing.B, names []string, now time.Time) *acme.IssueResult {
	b.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("leaf GenerateKey: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		b.Fatalf("leaf serial: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(90 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		b.Fatalf("leaf CreateCertificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		b.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return &acme.IssueResult{
		CertPEM:       certPEM,
		ChainPEM:      ca.pem,
		FullchainPEM:  append(append([]byte(nil), certPEM...), ca.pem...),
		PrivateKeyPEM: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		Serial:        serial.Text(16),
		NotBefore:     template.NotBefore,
		NotAfter:      template.NotAfter,
		CAName:        ca.cert.Subject.CommonName,
	}
}

// BenchmarkValidateIssuedScale measures certrepo's pre-save validation for a
// pool of 100/500/1000 real leaf+chain bundles: PEM parse, private-key match,
// SAN match, validity window, and chain signature check. The measured
// function is the same validateIssued called by SaveIssued on every renewal.
func BenchmarkValidateIssuedScale(b *testing.B) {
	ca := newBenchmarkCA(b)
	now := time.Now().UTC()
	names := []string{"validate.example.com", "www.validate.example.com"}

	for _, certs := range []int{100, 500, 1000} {
		b.Run(fmt.Sprintf("certs=%d", certs), func(b *testing.B) {
			results := make([]*acme.IssueResult, certs)
			for i := range results {
				results[i] = ca.issue(b, names, now)
			}

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				for _, result := range results {
					if _, _, err := validateIssued(result, names, now); err != nil {
						b.Fatalf("validateIssued: %v", err)
					}
				}
			}
			b.StopTimer()
			elapsed := b.Elapsed()
			validations := b.N * certs
			b.ReportMetric(float64(elapsed.Nanoseconds())/float64(validations), "ns/cert")
			b.ReportMetric(float64(validations)/elapsed.Seconds(), "certs/s")
			b.ReportMetric(float64(certs), "certs/op")
		})
	}
}
