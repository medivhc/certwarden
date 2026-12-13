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
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// testBundle assembles a signed bundle the way the server would, so the agent's
// bundle validation can be exercised without a running data plane.
func testBundle(t *testing.T, recipient [32]byte, names []string, mutate func(*x509.Certificate)) *protocol.Bundle {
	t.Helper()
	now := time.Now().UTC()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		return key
	}
	caKey := newKey()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Agent Test Root"},
		NotBefore:             now.Add(-48 * time.Hour),
		NotAfter:              now.Add(30 * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create ca: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse ca: %v", err)
	}

	leafKey := newKey()
	leafTemplate := &x509.Certificate{
		SerialNumber:       big.NewInt(2),
		Subject:            pkix.Name{CommonName: names[0]},
		DNSNames:           append([]string(nil), names...),
		NotBefore:          now.Add(-time.Hour),
		NotAfter:           now.Add(24 * time.Hour),
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm: x509.ECDSAWithSHA256,
	}
	if mutate != nil {
		mutate(leafTemplate)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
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
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	chainPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	sealed, err := cryptox.SealPrivateKey(recipient, keyPEM)
	if err != nil {
		t.Fatalf("seal key: %v", err)
	}
	bundle := &protocol.Bundle{
		Schema:            protocol.BundleSchema,
		CertificateID:     "cert_0123456789abcdef0123",
		Version:           1,
		PrimaryDomain:     names[0],
		Names:             append([]string(nil), names...),
		Issuer:            leaf.Issuer.String(),
		Serial:            leaf.SerialNumber.String(),
		NotBefore:         leaf.NotBefore.UTC(),
		NotAfter:          leaf.NotAfter.UTC(),
		FingerprintSHA256: certutil.Fingerprint(leaf),
		ChainPEM:          string(chainPEM),
		FullchainPEM:      string(append(append([]byte(nil), leafPEM...), chainPEM...)),
		SealedPrivateKey:  base64.RawURLEncoding.EncodeToString(sealed),
		SealedKeyAlg:      protocol.SealedKeyAlg,
	}
	digest, err := cryptox.BundleDigest(bundle)
	if err != nil {
		t.Fatalf("bundle digest: %v", err)
	}
	bundle.DigestSHA256 = digest
	return bundle
}

func TestInstallerValidateRejectsNonServerLeafProfiles(t *testing.T) {
	var recipient [32]byte
	if _, err := rand.Read(recipient[:]); err != nil {
		t.Fatalf("recipient: %v", err)
	}
	names := []string{"example.com", "*.example.com"}

	t.Run("server leaf", func(t *testing.T) {
		bundle := testBundle(t, recipient, names, nil)
		installer := NewInstallerWithKey(config.AgentConfig{OutputDir: t.TempDir()}, recipient)
		if _, err := installer.Validate(context.Background(), bundle); err != nil {
			t.Fatalf("rejected a valid bundle: %v", err)
		}
	})

	t.Run("ca leaf", func(t *testing.T) {
		bundle := testBundle(t, recipient, names, func(c *x509.Certificate) {
			c.IsCA = true
			c.BasicConstraintsValid = true
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		})
		installer := NewInstallerWithKey(config.AgentConfig{OutputDir: t.TempDir()}, recipient)
		_, err := installer.Validate(context.Background(), bundle)
		if err == nil || !strings.Contains(err.Error(), "CA certificate") {
			t.Fatalf("accepted a CA leaf bundle: %v", err)
		}
	})

	t.Run("client auth only", func(t *testing.T) {
		bundle := testBundle(t, recipient, names, func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		})
		installer := NewInstallerWithKey(config.AgentConfig{OutputDir: t.TempDir()}, recipient)
		if _, err := installer.Validate(context.Background(), bundle); err == nil {
			t.Fatal("accepted a client-auth-only bundle")
		}
	})
}
