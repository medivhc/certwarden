package certrepo

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/pkg/protocol"
)

var profileNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// makeProfileIssued issues an end-entity leaf from a test root after applying
// mutate, so tests can exercise forbidden certificate profiles.
func makeProfileIssued(t *testing.T, names []string, mutate func(*x509.Certificate)) issuedFixture {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ca key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Root"},
		NotBefore:             profileNow.Add(-48 * time.Hour),
		NotAfter:              profileNow.Add(48 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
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
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             profileNow.Add(-time.Hour),
		NotAfter:              profileNow.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if mutate != nil {
		mutate(tmpl)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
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
	return issuedFixture{
		result: &acme.IssueResult{
			CertPEM:       certPEM,
			ChainPEM:      chainPEM,
			FullchainPEM:  append(append([]byte(nil), certPEM...), chainPEM...),
			PrivateKeyPEM: append([]byte(nil), keyPEM...),
		},
		keyPEM: keyPEM,
		leaf:   leaf,
	}
}

func TestValidateIssuedRejectsForbiddenLeafProfiles(t *testing.T) {
	names := []string{"example.com"}
	tests := map[string]func(*x509.Certificate){
		"CA certificate": func(c *x509.Certificate) {
			c.IsCA = true
			c.BasicConstraintsValid = true
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		},
		"missing key usage": func(c *x509.Certificate) {
			c.KeyUsage = 0
		},
		"certSign usage": func(c *x509.Certificate) {
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		},
		"clientAuth EKU": func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		},
		"IP SAN": func(c *x509.Certificate) {
			c.IPAddresses = []net.IP{net.ParseIP("10.0.0.1")}
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			fixture := makeProfileIssued(t, names, mutate)
			if _, _, err := validateIssued(fixture.result, names, profileNow); err == nil {
				t.Fatal("validateIssued accepted a forbidden leaf profile")
			}
		})
	}

	t.Run("server leaf is accepted", func(t *testing.T) {
		fixture := makeProfileIssued(t, names, nil)
		if _, _, err := validateIssued(fixture.result, names, profileNow); err != nil {
			t.Fatalf("validateIssued rejected a valid leaf: %v", err)
		}
	})
}

func TestValidateIssuedRejectsInconsistentFullchainProfile(t *testing.T) {
	names := []string{"example.com"}
	base := makeProfileIssued(t, names, nil)
	other := makeProfileIssued(t, names, nil)

	t.Run("fullchain from another leaf", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = other.result.FullchainPEM
		if _, _, err := validateIssued(&result, names, profileNow); err == nil {
			t.Fatal("validateIssued accepted a fullchain that starts with another leaf")
		}
	})
	t.Run("fullchain missing the chain", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = base.result.CertPEM
		if _, _, err := validateIssued(&result, names, profileNow); err == nil {
			t.Fatal("validateIssued accepted a fullchain shorter than the chain")
		}
	})
	t.Run("fullchain not PEM", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = []byte("not pem")
		if _, _, err := validateIssued(&result, names, profileNow); err == nil {
			t.Fatal("validateIssued accepted a non-PEM fullchain")
		}
	})
	t.Run("empty fullchain is rebuilt", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = nil
		leaf, fullchain, err := validateIssued(&result, names, profileNow)
		if err != nil {
			t.Fatalf("validateIssued: %v", err)
		}
		if leaf == nil || string(fullchain) != string(result.CertPEM)+string(result.ChainPEM) {
			t.Fatal("rebuilt fullchain does not start with the leaf and chain")
		}
	})
}

// threeLevelChain builds root -> intermediate -> leaf and returns the PEM
// material needed to exercise ordering and duplicate handling.
func threeLevelChain(t *testing.T) (leafPEM, intermediatePEM, rootPEM []byte, keyPEM []byte) {
	t.Helper()
	newCA := func(cn string, serial int64, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, []byte, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("ca key: %v", err)
		}
		tmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(serial),
			Subject:               pkix.Name{CommonName: cn},
			NotBefore:             profileNow.Add(-48 * time.Hour),
			NotAfter:              profileNow.Add(48 * time.Hour),
			IsCA:                  true,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		}
		signer, signerKey := tmpl, key
		if parent != nil {
			signer, signerKey = parent, parentKey
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, signer, &key.PublicKey, signerKey)
		if err != nil {
			t.Fatalf("create %s: %v", cn, err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatalf("parse %s: %v", cn, err)
		}
		return cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), key
	}

	root, rootPEM, rootKey := newCA("Test Root", 10, nil, nil)
	intermediate, intermediatePEM, intermediateKey := newCA("Test Intermediate", 11, root, rootKey)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("leaf key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(12),
		Subject:      pkix.Name{CommonName: "example.com"},
		DNSNames:     []string{"example.com"},
		NotBefore:    profileNow.Add(-time.Hour),
		NotAfter:     profileNow.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, intermediate, &key.PublicKey, intermediateKey)
	if err != nil {
		t.Fatalf("leaf cert: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		intermediatePEM, rootPEM,
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

func TestValidateIssuedChainBoundariesThreeLevel(t *testing.T) {
	names := []string{"example.com"}
	leafPEM, intermediatePEM, rootPEM, keyPEM := threeLevelChain(t)
	newResult := func(chainPEM []byte) *acme.IssueResult {
		return &acme.IssueResult{
			CertPEM:       leafPEM,
			ChainPEM:      chainPEM,
			FullchainPEM:  append(append([]byte(nil), leafPEM...), chainPEM...),
			PrivateKeyPEM: append([]byte(nil), keyPEM...),
		}
	}

	t.Run("ordered intermediate and root", func(t *testing.T) {
		chain := append(append([]byte(nil), intermediatePEM...), rootPEM...)
		if _, _, err := validateIssued(newResult(chain), names, profileNow); err != nil {
			t.Fatalf("validateIssued rejected an ordered chain: %v", err)
		}
	})
	t.Run("reversed chain", func(t *testing.T) {
		chain := append(append([]byte(nil), rootPEM...), intermediatePEM...)
		if _, _, err := validateIssued(newResult(chain), names, profileNow); err == nil {
			t.Fatal("validateIssued accepted a reversed chain")
		}
	})
	t.Run("chain repeats the leaf", func(t *testing.T) {
		chain := append(append([]byte(nil), leafPEM...), intermediatePEM...)
		if _, _, err := validateIssued(newResult(chain), names, profileNow); err == nil {
			t.Fatal("validateIssued accepted a chain that repeats the leaf")
		}
	})
	t.Run("duplicate chain certificate", func(t *testing.T) {
		chain := append(append([]byte(nil), intermediatePEM...), intermediatePEM...)
		if _, _, err := validateIssued(newResult(chain), names, profileNow); err == nil {
			t.Fatal("validateIssued accepted a duplicated chain certificate")
		}
	})
	t.Run("chain smuggles a private key", func(t *testing.T) {
		chain := append(append([]byte(nil), keyPEM...), intermediatePEM...)
		if _, _, err := validateIssued(newResult(chain), names, profileNow); err == nil {
			t.Fatal("validateIssued accepted a non-certificate PEM block in the chain")
		}
	})
}

// TestSaveIssuedRejectsForbiddenProfile proves the persistence boundary also
// refuses the certificate and writes no files.
func TestSaveIssuedRejectsForbiddenProfile(t *testing.T) {
	ctx := context.Background()
	svc, _, _, dataDir := newTestService(t)
	names := []string{"example.com"}
	fixture := makeProfileIssued(t, names, func(c *x509.Certificate) {
		c.IsCA = true
		c.BasicConstraintsValid = true
		c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
	})
	_, err := svc.SaveIssued(ctx, fixture.result, IssueMeta{
		PrimaryDomain: "example.com",
		Names:         names,
		KeyType:       protocol.KeyTypeECDSAP256,
	})
	if err == nil {
		t.Fatal("SaveIssued accepted a CA certificate as a leaf")
	}
	if !errors.Is(err, certutil.ErrInvalid) {
		t.Fatalf("error = %v, want certutil.ErrInvalid", err)
	}
	certsDir := filepath.Join(dataDir, "certs")
	if entries, statErr := os.ReadDir(certsDir); statErr == nil && len(entries) > 0 {
		t.Fatalf("SaveIssued wrote %d certificate directories for a rejected profile", len(entries))
	}
}
