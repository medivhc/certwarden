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

// generateAuditChain builds a root and a leaf whose profile is then mutated by
// the caller. It lets the issuance boundary test malformed CA output that
// crypto/x509 parses happily but a certificate consumer must reject.
func generateAuditChain(t *testing.T, mutate func(*x509.Certificate)) (certPEM, chainPEM, keyPEM []byte, roots *x509.CertPool) {
	t.Helper()
	now := time.Now().UTC()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("root key: %v", err)
	}
	rootTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Audit Root"},
		NotBefore:             now.Add(-24 * time.Hour),
		NotAfter:              now.Add(400 * 24 * time.Hour),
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
		Subject:               pkix.Name{CommonName: "example.com"},
		DNSNames:              []string{"example.com"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(90 * 24 * time.Hour),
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
	tests := []struct {
		name   string
		mutate func(*x509.Certificate)
	}{
		{"ca leaf", func(l *x509.Certificate) {
			l.IsCA = true
			l.KeyUsage = x509.KeyUsageCertSign
		}},
		{"extra ip san", func(l *x509.Certificate) {
			l.IPAddresses = []net.IP{net.ParseIP("10.0.0.1")}
		}},
		{"inverted validity", func(l *x509.Certificate) {
			l.NotBefore = now.Add(time.Hour)
			l.NotAfter = now.Add(-time.Hour)
		}},
		{"excessive lifetime", func(l *x509.Certificate) {
			l.NotBefore = now.Add(-time.Hour)
			l.NotAfter = now.Add(900 * 24 * time.Hour)
		}},
		{"zero serial", func(l *x509.Certificate) {
			l.SerialNumber = big.NewInt(0)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			certPEM, chainPEM, keyPEM, roots := generateAuditChain(t, tc.mutate)
			if _, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com"}, roots, now); !errors.Is(err, ErrCertificateInvalid) {
				t.Fatalf("validateIssued error = %v, want ErrCertificateInvalid", err)
			}
		})
	}

	certPEM, chainPEM, keyPEM, roots := generateAuditChain(t, nil)
	if _, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com"}, roots, now); err != nil {
		t.Fatalf("valid certificate rejected: %v", err)
	}
}
