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
	"net"
	"testing"
	"time"

	"github.com/go-acme/lego/v4/certcrypto"
)

// issueBoundaryChain builds a root and one leaf, letting each test mutate the
// leaf template to exercise a specific boundary input.
func issueBoundaryChain(t *testing.T, names []string, notBefore, notAfter time.Time, mutate func(*x509.Certificate)) (certPEM, chainPEM, keyPEM []byte, roots *x509.CertPool) {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("root key: %v", err)
	}
	rootTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Boundary Root"},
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
	cn := "example.com"
	if len(names) > 0 {
		cn = names[0]
	}
	leafTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: cn},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if mutate != nil {
		mutate(leafTemplate)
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

func TestValidateIssuedRejectsMissingChain(t *testing.T) {
	now := time.Now().UTC()
	certPEM, _, keyPEM, roots := issueBoundaryChain(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(time.Hour), nil)

	_, err := validateIssued(certPEM, nil, keyPEM, []string{"example.com"}, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid", err)
	}
}

func TestValidateIssuedRejectsNonLeafProfiles(t *testing.T) {
	now := time.Now().UTC()
	cases := map[string]func(*x509.Certificate){
		"ca leaf": func(c *x509.Certificate) {
			c.IsCA = true
			c.BasicConstraintsValid = true
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		},
		"ip san": func(c *x509.Certificate) {
			c.IPAddresses = []net.IP{net.ParseIP("10.0.0.1")}
		},
		"client auth eku": func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		},
		"key agreement only": func(c *x509.Certificate) {
			c.KeyUsage = x509.KeyUsageKeyAgreement
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			certPEM, chainPEM, keyPEM, roots := issueBoundaryChain(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(time.Hour), mutate)
			if _, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com"}, roots, now); !errors.Is(err, ErrCertificateInvalid) {
				t.Fatalf("error = %v, want ErrCertificateInvalid", err)
			}
		})
	}
}

func TestValidateIssuedRejectsInvertedValidityWindow(t *testing.T) {
	now := time.Now().UTC()
	certPEM, chainPEM, keyPEM, roots := issueBoundaryChain(t, []string{"example.com"}, now.Add(time.Minute), now.Add(30*time.Second), nil)

	_, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com"}, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid", err)
	}
}

func TestValidateIssuedRejectsMalformedChains(t *testing.T) {
	now := time.Now().UTC()
	certPEM, chainPEM, keyPEM, roots := issueBoundaryChain(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(time.Hour), nil)

	if _, err := validateIssued(certPEM, []byte("not pem"), keyPEM, []string{"example.com"}, roots, now); !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("garbage chain error = %v, want ErrCertificateInvalid", err)
	}

	oversized := make([]byte, 0, len(chainPEM)*33)
	for i := 0; i < 33; i++ {
		oversized = append(oversized, chainPEM...)
	}
	if _, err := validateIssued(certPEM, oversized, keyPEM, []string{"example.com"}, roots, now); !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("oversized chain error = %v, want ErrCertificateInvalid", err)
	}

	unrelatedPEM, _, _, _ := issueBoundaryChain(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(time.Hour), nil)
	if _, err := validateIssued(certPEM, unrelatedPEM, keyPEM, []string{"example.com"}, roots, now); err == nil {
		t.Fatal("accepted a chain that does not sign the leaf")
	}
}

func TestValidateIssuedSANBoundaries(t *testing.T) {
	now := time.Now().UTC()

	t.Run("duplicate san", func(t *testing.T) {
		certPEM, chainPEM, keyPEM, roots := issueBoundaryChain(t, []string{"example.com", "example.com"}, now.Add(-time.Hour), now.Add(time.Hour), nil)
		if _, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com"}, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("error = %v, want ErrCertificateInvalid", err)
		}
	})

	t.Run("no san with common name", func(t *testing.T) {
		certPEM, chainPEM, keyPEM, roots := issueBoundaryChain(t, nil, now.Add(-time.Hour), now.Add(time.Hour), nil)
		if _, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com"}, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("error = %v, want ErrCertificateInvalid", err)
		}
	})

	t.Run("wildcard mismatch", func(t *testing.T) {
		certPEM, chainPEM, keyPEM, roots := issueBoundaryChain(t, []string{"*.example.com"}, now.Add(-time.Hour), now.Add(time.Hour), nil)
		if _, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"www.example.com"}, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("error = %v, want ErrCertificateInvalid", err)
		}
	})
}
