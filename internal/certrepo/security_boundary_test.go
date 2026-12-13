package certrepo

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// makeIssuedCustom builds a CA-signed leaf whose template the test can mutate
// to exercise malformed issuance results independently of the shared fixture.
func makeIssuedCustom(t *testing.T, names []string, notBefore, notAfter time.Time, mutate func(*x509.Certificate)) issuedFixture {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ca key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Boundary Root"},
		NotBefore:             notBefore.Add(-24 * time.Hour),
		NotAfter:              notAfter.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("ca cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse ca: %v", err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("leaf key: %v", err)
	}
	cn := "example.com"
	if len(names) > 0 {
		cn = names[0]
	}
	template := &x509.Certificate{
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
		mutate(template)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, template, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("leaf cert: %v", err)
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	chainPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	fullchain := append(append([]byte(nil), certPEM...), chainPEM...)
	sum := sha256.Sum256(leaf.Raw)
	return issuedFixture{
		result: &acme.IssueResult{
			CertPEM:       certPEM,
			ChainPEM:      chainPEM,
			FullchainPEM:  fullchain,
			PrivateKeyPEM: append([]byte(nil), keyPEM...),
			Serial:        leaf.SerialNumber.Text(16),
			Fingerprint:   hex.EncodeToString(sum[:]),
			NotBefore:     notBefore,
			NotAfter:      notAfter,
		},
		keyPEM: keyPEM,
		leaf:   leaf,
	}
}

func TestValidateIssuedRejectsNonLeafProfiles(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}
	cases := map[string]func(*x509.Certificate){
		"ca leaf": func(c *x509.Certificate) {
			c.IsCA = true
			c.BasicConstraintsValid = true
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		},
		"ip san": func(c *x509.Certificate) {
			c.IPAddresses = []net.IP{net.ParseIP("10.0.0.1")}
		},
		"email san": func(c *x509.Certificate) {
			c.EmailAddresses = []string{"ops@example.com"}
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
			fix := makeIssuedCustom(t, names, now.Add(-time.Hour), now.Add(time.Hour), mutate)
			if _, _, err := validateIssued(fix.result, names, now); err == nil {
				t.Fatal("accepted an invalid leaf profile")
			}
		})
	}
}

func TestValidateIssuedRejectsInvertedValidityWindow(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	fix := makeIssuedCustom(t, []string{"example.com"}, now.Add(time.Minute), now.Add(30*time.Second), nil)

	if _, _, err := validateIssued(fix.result, []string{"example.com"}, now); err == nil {
		t.Fatal("accepted an inverted validity window")
	}
}

func TestValidateIssuedChainAndFullchainBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	t.Run("empty chain on ca-signed leaf", func(t *testing.T) {
		fix := makeIssuedCustom(t, names, now.Add(-time.Hour), now.Add(time.Hour), nil)
		fix.result.ChainPEM = nil
		fix.result.FullchainPEM = fix.result.CertPEM
		if _, _, err := validateIssued(fix.result, names, now); err == nil {
			t.Fatal("accepted a CA-signed leaf without its issuer chain")
		}
	})

	t.Run("fullchain leaf mismatch", func(t *testing.T) {
		fix := makeIssuedCustom(t, names, now.Add(-time.Hour), now.Add(time.Hour), nil)
		other := makeIssuedCustom(t, names, now.Add(-time.Hour), now.Add(time.Hour), nil)
		fix.result.FullchainPEM = other.result.CertPEM
		if _, _, err := validateIssued(fix.result, names, now); err == nil {
			t.Fatal("accepted a fullchain that starts with a different leaf")
		}
	})

	t.Run("fullchain chain mismatch", func(t *testing.T) {
		fix := makeIssuedCustom(t, names, now.Add(-time.Hour), now.Add(time.Hour), nil)
		other := makeIssuedCustom(t, names, now.Add(-time.Hour), now.Add(time.Hour), nil)
		fix.result.FullchainPEM = append(append([]byte(nil), fix.result.CertPEM...), other.result.ChainPEM...)
		if _, _, err := validateIssued(fix.result, names, now); err == nil {
			t.Fatal("accepted a fullchain with a chain that differs from chain.pem")
		}
	})

	t.Run("duplicate chain certificate", func(t *testing.T) {
		fix := makeIssuedCustom(t, names, now.Add(-time.Hour), now.Add(time.Hour), nil)
		fix.result.ChainPEM = append(append([]byte(nil), fix.result.ChainPEM...), fix.result.ChainPEM...)
		fix.result.FullchainPEM = append(append([]byte(nil), fix.result.CertPEM...), fix.result.ChainPEM...)
		if _, _, err := validateIssued(fix.result, names, now); err == nil {
			t.Fatal("accepted a chain containing a duplicate certificate")
		}
	})

	t.Run("chain that does not sign leaf", func(t *testing.T) {
		fix := makeIssuedCustom(t, names, now.Add(-time.Hour), now.Add(time.Hour), nil)
		other := makeIssuedCustom(t, names, now.Add(-time.Hour), now.Add(time.Hour), nil)
		fix.result.ChainPEM = other.result.ChainPEM
		fix.result.FullchainPEM = append(append([]byte(nil), fix.result.CertPEM...), fix.result.ChainPEM...)
		if _, _, err := validateIssued(fix.result, names, now); err == nil {
			t.Fatal("accepted a chain that does not sign the leaf")
		}
	})
}

func TestNormalizeNamesRejectsMalformedMeta(t *testing.T) {
	overlong := strings.Repeat("a", 64) + ".example.com"
	for _, name := range []string{"", "exa mple.com", "a_b.example.com", "192.0.2.1", "*.com", "-bad.example.com", overlong} {
		if _, err := normalizeNames([]string{name}); err == nil {
			t.Errorf("normalizeNames(%q) accepted a malformed name", name)
		}
	}
}

func TestValidateKeyTypeBoundaries(t *testing.T) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ec key: %v", err)
	}
	p384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("p384 key: %v", err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}

	if err := validateKeyType(protocol.KeyTypeECDSAP256, &x509.Certificate{PublicKey: &ecKey.PublicKey}); err != nil {
		t.Fatalf("p256 rejected: %v", err)
	}
	if err := validateKeyType(protocol.KeyTypeECDSAP256, &x509.Certificate{PublicKey: &p384Key.PublicKey}); err == nil {
		t.Fatal("accepted a P-384 key for ecdsa-p256")
	}
	if err := validateKeyType(protocol.KeyTypeRSA2048, &x509.Certificate{PublicKey: &rsaKey.PublicKey}); err != nil {
		t.Fatalf("rsa-2048 rejected: %v", err)
	}
	if err := validateKeyType(protocol.KeyTypeRSA4096, &x509.Certificate{PublicKey: &rsaKey.PublicKey}); err == nil {
		t.Fatal("accepted a 2048-bit key for rsa-4096")
	}
	if err := validateKeyType(protocol.KeyType(""), &x509.Certificate{PublicKey: &ecKey.PublicKey}); err == nil {
		t.Fatal("accepted an empty key type")
	}
}
