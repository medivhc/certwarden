package acme

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/go-acme/lego/v4/certcrypto"
	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func generateTestChain(t *testing.T, names []string, notBefore, notAfter time.Time) (certPEM, chainPEM, keyPEM []byte, roots *x509.CertPool) {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("root key: %v", err)
	}
	rootTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Root"},
		NotBefore:             notBefore.Add(-time.Hour),
		NotAfter:              notAfter.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatalf("parse root: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("leaf key: %v", err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, root, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create leaf: %v", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	chainPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
	keyPEM = certcrypto.PEMEncode(leafKey)
	roots = x509.NewCertPool()
	roots.AddCert(root)
	return certPEM, chainPEM, keyPEM, roots
}

func TestValidateIssuedSuccess(t *testing.T) {
	now := time.Now().UTC()
	names := []string{"example.com", "www.example.com"}
	certPEM, chainPEM, keyPEM, roots := generateTestChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour))

	got, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now)
	if err != nil {
		t.Fatalf("validateIssued: %v", err)
	}
	if got.leaf == nil || len(got.fullchain) == 0 {
		t.Fatal("missing validation output")
	}
	if got.leaf.SerialNumber.String() != "2" {
		t.Fatalf("serial = %s, want 2", got.leaf.SerialNumber)
	}
	if certificateFingerprint(got.leaf) == "" {
		t.Fatal("empty fingerprint")
	}
}

func TestValidateIssuedSANMismatch(t *testing.T) {
	now := time.Now().UTC()
	certPEM, chainPEM, keyPEM, roots := generateTestChain(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(24*time.Hour))

	_, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com", "www.example.com"}, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid", err)
	}
}

func TestValidateIssuedExpired(t *testing.T) {
	now := time.Now().UTC()
	certPEM, chainPEM, keyPEM, roots := generateTestChain(t, []string{"example.com"}, now.Add(-48*time.Hour), now.Add(-time.Hour))

	_, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com"}, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid", err)
	}
}

func TestValidateIssuedKeyMismatch(t *testing.T) {
	now := time.Now().UTC()
	certPEM, chainPEM, _, roots := generateTestChain(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(24*time.Hour))
	otherKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("other key: %v", err)
	}
	keyPEM := certcrypto.PEMEncode(otherKey)

	_, err = validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com"}, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid", err)
	}
}

func TestValidateIssuedRejectsInvalidValidityWindow(t *testing.T) {
	now := time.Now().UTC()
	names := []string{"example.com"}

	t.Run("inverted window", func(t *testing.T) {
		certPEM, chainPEM, keyPEM, roots := generateTestChain(t, names, now.Add(2*time.Minute), now.Add(time.Minute))
		if _, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("error = %v, want ErrCertificateInvalid", err)
		}
	})
	t.Run("overlong window", func(t *testing.T) {
		notBefore := now.Add(-time.Hour)
		notAfter := notBefore.Add(certutil.MaxCertificateLifetime + time.Second)
		certPEM, chainPEM, keyPEM, roots := generateTestChain(t, names, notBefore, notAfter)
		if _, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("error = %v, want ErrCertificateInvalid", err)
		}
	})
}

func TestNormalizeNames(t *testing.T) {
	got, err := normalizeNames([]string{" Example.COM. ", "www.example.com", "example.com", "*.example.com"})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	want := []string{"example.com", "www.example.com", "*.example.com"}
	if len(got) != len(want) {
		t.Fatalf("names = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("names = %v, want %v", got, want)
		}
	}
	idn, err := normalizeNames([]string{"MÜNCHEN.example", "*.Bücher.example"})
	if err != nil {
		t.Fatalf("normalize idn: %v", err)
	}
	wantIDN := []string{"xn--mnchen-3ya.example", "*.xn--bcher-kva.example"}
	for i := range wantIDN {
		if idn[i] != wantIDN[i] {
			t.Fatalf("idn names = %v, want %v", idn, wantIDN)
		}
	}
	for _, bad := range [][]string{{}, {""}, {"*.*.example.com"}, {"a..b"}, {"bad_name.example"}, {"exam\nple.com"}} {
		if _, err := normalizeNames(bad); err == nil {
			t.Fatalf("expected error for %v", bad)
		}
	}
}

func TestLegoKeyType(t *testing.T) {
	tests := map[string]string{
		"":           "P256",
		"ecdsa-p256": "P256",
		"rsa-2048":   "2048",
		"rsa-4096":   "4096",
	}
	for input, want := range tests {
		got, err := legoKeyType(protocol.KeyType(input))
		if err != nil {
			t.Fatalf("%q: %v", input, err)
		}
		if string(got) != want {
			t.Fatalf("%q: got %q, want %q", input, got, want)
		}
	}
	if _, err := legoKeyType(protocol.KeyType("ed25519")); err == nil {
		t.Fatal("expected unsupported key type error")
	}
}
