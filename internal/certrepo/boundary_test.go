package certrepo

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
)

func TestValidateIssuedLifecycleBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	t.Run("expires exactly now", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(-time.Hour), now)
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate that expires at the validation instant")
		}
	})
	t.Run("one second of remaining life", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(-time.Hour), now.Add(time.Second))
		if _, _, err := validateIssued(fixture.result, names, now); err != nil {
			t.Fatalf("rejected a still-valid certificate: %v", err)
		}
	})
	t.Run("not before exactly within skew", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(nameValidationSkew), now.Add(24*time.Hour))
		if _, _, err := validateIssued(fixture.result, names, now); err != nil {
			t.Fatalf("rejected NotBefore at the skew boundary: %v", err)
		}
	})
	t.Run("not before beyond skew", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(nameValidationSkew+time.Second), now.Add(24*time.Hour))
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate that is not valid yet")
		}
	})
}

// TestValidateIssuedFullchainBoundary guards the invariant that the stored
// fullchain starts with the certificate described by the version metadata.
func TestValidateIssuedFullchainBoundary(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}
	base := makeIssued(t, names, now.Add(-time.Hour), now.Add(24*time.Hour))
	other := makeIssued(t, []string{"other.example"}, now.Add(-time.Hour), now.Add(24*time.Hour))

	t.Run("mismatched fullchain", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = other.result.FullchainPEM
		if _, _, err := validateIssued(&result, names, now); err == nil {
			t.Fatal("accepted a fullchain whose leaf is a different certificate")
		}
	})
	t.Run("fullchain without a PEM block", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = []byte("fullchain")
		if _, _, err := validateIssued(&result, names, now); err == nil {
			t.Fatal("accepted a non-PEM fullchain")
		}
	})
	t.Run("leaf-only fullchain", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = nil
		if _, _, err := validateIssued(&result, names, now); err != nil {
			t.Fatalf("rejected a fullchain that is derived from cert+chain: %v", err)
		}
	})
	t.Run("chain not signing the leaf", func(t *testing.T) {
		result := *base.result
		result.ChainPEM = other.result.ChainPEM
		result.FullchainPEM = nil
		if _, _, err := validateIssued(&result, names, now); err == nil {
			t.Fatal("accepted a chain issuer unrelated to the leaf")
		}
	})
	t.Run("malformed chain PEM", func(t *testing.T) {
		result := *base.result
		result.ChainPEM = []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n")
		result.FullchainPEM = nil
		if _, _, err := validateIssued(&result, names, now); err == nil {
			t.Fatal("accepted a malformed chain")
		}
	})
}

// TestValidateIssuedSANBoundaries covers duplicate and wildcard SAN confusion
// reaching the repository directly.
func TestValidateIssuedSANBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	t.Run("duplicate leaf SAN", func(t *testing.T) {
		fixture := makeIssued(t, []string{"example.com", "example.com"}, now.Add(-time.Hour), now.Add(24*time.Hour))
		if _, _, err := validateIssued(fixture.result, []string{"example.com"}, now); err == nil {
			t.Fatal("accepted a leaf with duplicate SANs")
		}
	})
	t.Run("wildcard requested, exact issued", func(t *testing.T) {
		fixture := makeIssued(t, []string{"www.example.com"}, now.Add(-time.Hour), now.Add(24*time.Hour))
		if _, _, err := validateIssued(fixture.result, []string{"*.example.com"}, now); err == nil {
			t.Fatal("accepted an exact certificate for a wildcard request")
		}
	})
	t.Run("exact requested, wildcard issued", func(t *testing.T) {
		fixture := makeIssued(t, []string{"*.example.com"}, now.Add(-time.Hour), now.Add(24*time.Hour))
		if _, _, err := validateIssued(fixture.result, []string{"www.example.com"}, now); err == nil {
			t.Fatal("accepted a wildcard certificate for an exact request")
		}
	})
}

// TestValidateIssuedExtKeyUsage rejects certificates that cannot be used for
// TLS serving even though their SANs and key match.
func TestValidateIssuedExtKeyUsage(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	t.Run("client auth only", func(t *testing.T) {
		fixture := makeIssuedWithEKU(t, names, true, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, now)
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a client-auth-only certificate")
		}
	})
	t.Run("no EKU means any usage", func(t *testing.T) {
		fixture := makeIssuedWithEKU(t, names, true, nil, now)
		if _, _, err := validateIssued(fixture.result, names, now); err != nil {
			t.Fatalf("rejected a certificate without an EKU extension: %v", err)
		}
	})
	t.Run("non-CA chain issuer", func(t *testing.T) {
		fixture := makeIssuedWithEKU(t, names, false, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, now)
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a chain whose issuer is not a CA")
		}
	})
}

// makeIssuedWithEKU builds a single-leaf chain where the issuer's CA bit and
// the leaf EKU can be varied. It intentionally bypasses makeIssued so existing
// fixtures stay untouched.
func makeIssuedWithEKU(t *testing.T, names []string, parentIsCA bool, eku []x509.ExtKeyUsage, now time.Time) issuedFixture {
	t.Helper()
	parentKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("parent key: %v", err)
	}
	parentTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(11),
		Subject:               pkix.Name{CommonName: "Boundary Issuer"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(48 * time.Hour),
		IsCA:                  parentIsCA,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	parentDER, err := x509.CreateCertificate(rand.Reader, parentTemplate, parentTemplate, &parentKey.PublicKey, parentKey)
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	parent, err := x509.ParseCertificate(parentDER)
	if err != nil {
		t.Fatalf("parse parent: %v", err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("leaf key: %v", err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(12),
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           eku,
		BasicConstraintsValid: true,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, parent, &leafKey.PublicKey, parentKey)
	if err != nil {
		t.Fatalf("create leaf: %v", err)
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	chainPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: parentDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	fullchain := append(append([]byte(nil), certPEM...), chainPEM...)
	return issuedFixture{
		result: &acme.IssueResult{
			CertPEM:       certPEM,
			ChainPEM:      chainPEM,
			FullchainPEM:  fullchain,
			PrivateKeyPEM: keyPEM,
		},
		keyPEM: keyPEM,
		leaf:   leaf,
	}
}
