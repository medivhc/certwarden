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

// issuedMaterial builds a root/leaf pair and lets the caller mutate the leaf
// template, so boundary cases (extra SAN types, CA bit, duplicate SANs) can be
// exercised through the real validateIssued path.
func issuedMaterial(t *testing.T, names []string, notBefore, notAfter time.Time, mutate func(*x509.Certificate)) (certPEM, chainPEM, keyPEM []byte, roots *x509.CertPool) {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("root key: %v", err)
	}
	rootTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(101),
		Subject:               pkix.Name{CommonName: "Boundary Root"},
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
		SerialNumber:          big.NewInt(102),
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

func TestValidateIssuedRejectsExtraIPSAN(t *testing.T) {
	now := time.Now().UTC()
	names := []string{"example.com"}
	certPEM, chainPEM, keyPEM, roots := issuedMaterial(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), func(leaf *x509.Certificate) {
		leaf.IPAddresses = []net.IP{net.ParseIP("192.0.2.10")}
	})
	_, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid for an unrequested IP SAN", err)
	}
}

func TestValidateIssuedRejectsDuplicateSAN(t *testing.T) {
	now := time.Now().UTC()
	certPEM, chainPEM, keyPEM, roots := issuedMaterial(t, []string{"example.com", "example.com"}, now.Add(-time.Hour), now.Add(24*time.Hour), nil)
	_, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"example.com"}, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid for duplicate SANs", err)
	}
}

func TestValidateIssuedRejectsCAPEMAsLeaf(t *testing.T) {
	now := time.Now().UTC()
	names := []string{"example.com"}
	// Make the leaf itself a CA; the private key still matches, so only the
	// structural check can catch it.
	certPEM, chainPEM, keyPEM, roots := issuedMaterial(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), func(leaf *x509.Certificate) {
		leaf.IsCA = true
		leaf.BasicConstraintsValid = true
		leaf.KeyUsage |= x509.KeyUsageCertSign
	})
	_, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid for a CA leaf", err)
	}
}

func TestValidateIssuedNotYetValid(t *testing.T) {
	now := time.Now().UTC()
	names := []string{"example.com"}
	certPEM, chainPEM, keyPEM, roots := issuedMaterial(t, names, now.Add(nameValidationSkew+time.Minute), now.Add(24*time.Hour), nil)
	_, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid for a not-yet-valid certificate", err)
	}
}

func TestValidateIssuedTruncatedCertificate(t *testing.T) {
	now := time.Now().UTC()
	names := []string{"example.com"}
	certPEM, chainPEM, keyPEM, roots := issuedMaterial(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), nil)
	_, err := validateIssued(certPEM[:len(certPEM)/2], chainPEM, keyPEM, names, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid for a truncated certificate", err)
	}
}
