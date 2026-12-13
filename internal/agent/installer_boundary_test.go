package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func makeInstallerBundle(t *testing.T, names []string, notBefore, notAfter time.Time, mutate func(*x509.Certificate)) *protocol.Bundle {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if mutate != nil {
		mutate(template)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	bundle := &protocol.Bundle{
		Schema:            protocol.BundleSchema,
		CertificateID:     "cert_0123456789abcdefghij",
		Version:           1,
		PrimaryDomain:     names[0],
		Names:             append([]string(nil), names...),
		Issuer:            leaf.Issuer.String(),
		Serial:            leaf.SerialNumber.String(),
		NotBefore:         leaf.NotBefore,
		NotAfter:          leaf.NotAfter,
		FingerprintSHA256: certutil.Fingerprint(leaf),
		ChainPEM:          "",
		FullchainPEM:      string(certPEM),
		SealedPrivateKey:  base64.RawURLEncoding.EncodeToString([]byte("sealed-key")),
		SealedKeyAlg:      protocol.SealedKeyAlg,
	}
	digest, err := cryptox.BundleDigest(bundle)
	if err != nil {
		t.Fatalf("bundle digest: %v", err)
	}
	bundle.DigestSHA256 = digest
	return bundle
}

func newBoundaryInstaller(t *testing.T, now time.Time) *InstallerService {
	t.Helper()
	installer := NewInstallerWithKey(config.AgentConfig{OutputDir: t.TempDir()}, [32]byte{})
	installer.now = func() time.Time { return now }
	return installer
}

func TestInstallerValidateLeafBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	if _, err := newBoundaryInstaller(t, now).Validate(context.Background(), makeInstallerBundle(t, names, now.Add(-time.Hour), now.Add(time.Hour), nil)); err != nil {
		t.Fatalf("valid bundle rejected: %v", err)
	}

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
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			bundle := makeInstallerBundle(t, names, now.Add(-time.Hour), now.Add(time.Hour), mutate)
			if _, err := newBoundaryInstaller(t, now).Validate(context.Background(), bundle); err == nil {
				t.Fatal("accepted an invalid leaf profile")
			}
		})
	}
}

func TestInstallerValidateTimeBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	for name, window := range map[string][2]time.Time{
		"expired":         {now.Add(-2 * time.Hour), now},
		"not valid yet":   {now.Add(6 * time.Minute), now.Add(time.Hour)},
		"inverted window": {now.Add(time.Minute), now.Add(30 * time.Second)},
	} {
		t.Run(name, func(t *testing.T) {
			bundle := makeInstallerBundle(t, names, window[0], window[1], nil)
			if _, err := newBoundaryInstaller(t, now).Validate(context.Background(), bundle); err == nil {
				t.Fatal("accepted a bundle outside its validity window")
			}
		})
	}

	// A small clock skew is tolerated at the boundary.
	bundle := makeInstallerBundle(t, names, now.Add(5*time.Minute), now.Add(time.Hour), nil)
	if _, err := newBoundaryInstaller(t, now).Validate(context.Background(), bundle); err != nil {
		t.Fatalf("rejected NotBefore at the skew boundary: %v", err)
	}
}
