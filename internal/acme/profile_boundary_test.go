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
)

// generateProfileChain issues root -> leaf with a caller-tuned leaf profile so
// the post-issuance validation can be exercised against CA outputs that are
// signed correctly but are not usable server certificates.
func generateProfileChain(t *testing.T, names []string, notBefore, notAfter time.Time, mutate func(*x509.Certificate)) (certPEM, chainPEM, keyPEM []byte, roots *x509.CertPool) {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("root key: %v", err)
	}
	rootTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Profile Root"},
		NotBefore:             notBefore.Add(-time.Hour),
		NotAfter:              notAfter.Add(48 * time.Hour),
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

func TestValidateIssuedRejectsUnsafeLeafProfiles(t *testing.T) {
	now := time.Now().UTC()
	names := []string{"example.com"}

	t.Run("ca leaf", func(t *testing.T) {
		certPEM, chainPEM, keyPEM, roots := generateProfileChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), func(c *x509.Certificate) {
			c.IsCA = true
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		})
		if _, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("accepted a CA leaf: %v", err)
		}
	})

	t.Run("client auth only", func(t *testing.T) {
		certPEM, chainPEM, keyPEM, roots := generateProfileChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		})
		if _, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("accepted a client-auth-only leaf: %v", err)
		}
	})

	t.Run("missing private key", func(t *testing.T) {
		certPEM, chainPEM, _, roots := generateProfileChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), nil)
		if _, err := validateIssued(certPEM, chainPEM, nil, names, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("accepted a certificate without a private key: %v", err)
		}
	})

	t.Run("empty chain is still accepted", func(t *testing.T) {
		// The ACME issuer may be configured without an issued-root anchor; the
		// profile and name checks must still run before persistence.
		certPEM, _, keyPEM, roots := generateProfileChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), nil)
		if _, err := validateIssued(certPEM, nil, keyPEM, names, roots, now); err != nil {
			t.Fatalf("rejected a valid certificate without a chain: %v", err)
		}
	})
}
