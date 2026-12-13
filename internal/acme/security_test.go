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
)

// TestValidateIssuedRejectsForbiddenLeafProfiles covers profiles that must be
// rejected even when the CA returns no issuer chain to verify.
func TestValidateIssuedRejectsForbiddenLeafProfiles(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	makeLeaf := func(t *testing.T, mutate func(*x509.Certificate)) (certPEM, keyPEM []byte) {
		t.Helper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		tmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(3),
			Subject:               pkix.Name{CommonName: "example.com"},
			DNSNames:              []string{"example.com"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(time.Hour),
			KeyUsage:              x509.KeyUsageDigitalSignature,
			ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			BasicConstraintsValid: true,
		}
		if mutate != nil {
			mutate(tmpl)
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatalf("create certificate: %v", err)
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatalf("marshal key: %v", err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	}

	tests := map[string]func(*x509.Certificate){
		"CA certificate": func(c *x509.Certificate) {
			c.IsCA = true
			c.BasicConstraintsValid = true
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		},
		"clientAuth only": func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		},
		"no key usage": func(c *x509.Certificate) {
			c.KeyUsage = 0
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			certPEM, keyPEM := makeLeaf(t, mutate)
			_, err := validateIssued(certPEM, nil, keyPEM, names, nil, now)
			if !errors.Is(err, ErrCertificateInvalid) {
				t.Fatalf("error = %v, want ErrCertificateInvalid", err)
			}
		})
	}

	t.Run("valid leaf", func(t *testing.T) {
		certPEM, keyPEM := makeLeaf(t, nil)
		if _, err := validateIssued(certPEM, nil, keyPEM, names, nil, now); err != nil {
			t.Fatalf("validateIssued rejected a valid leaf: %v", err)
		}
	})
}

// TestValidateIssuedRejectsChainWithPrivateKey proves a key block cannot be
// smuggled into chainPEM and later persisted or shipped to agents.
func TestValidateIssuedRejectsChainWithPrivateKey(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}
	certPEM, chainPEM, keyPEM, roots := generateTestChain(t, names, now.Add(-time.Hour), now.Add(time.Hour))

	mixed := append(append([]byte(nil), keyPEM...), chainPEM...)
	if _, err := validateIssued(certPEM, mixed, keyPEM, names, roots, now); !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid", err)
	}
}
