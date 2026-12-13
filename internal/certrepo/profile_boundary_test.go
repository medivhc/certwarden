package certrepo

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

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/certutil"
)

// issueChain builds a root -> intermediate -> leaf chain so chain-ordering and
// leaf-profile regressions can be exercised without an ACME server.
type issueChain struct {
	result  *acme.IssueResult
	leafPEM []byte
}

func makeIssueChain(t *testing.T, names []string, notBefore, notAfter time.Time, mutateLeaf func(*x509.Certificate)) issueChain {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		return key
	}
	create := func(tmpl, parent *x509.Certificate, pub any, signer any) ([]byte, *x509.Certificate) {
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
		if err != nil {
			t.Fatalf("create certificate: %v", err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatalf("parse certificate: %v", err)
		}
		return der, cert
	}

	rootKey := newKey()
	rootTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Boundary Root"},
		NotBefore:             notBefore.Add(-48 * time.Hour),
		NotAfter:              notAfter.Add(48 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	rootDER, root := create(rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)

	intermediateKey := newKey()
	intermediateTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "Boundary Intermediate"},
		NotBefore:             notBefore.Add(-24 * time.Hour),
		NotAfter:              notAfter.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	intermediateDER, intermediate := create(intermediateTemplate, root, &intermediateKey.PublicKey, rootKey)

	leafKey := newKey()
	leafTemplate := &x509.Certificate{
		SerialNumber:       big.NewInt(3),
		Subject:            pkix.Name{CommonName: names[0]},
		DNSNames:           append([]string(nil), names...),
		NotBefore:          notBefore,
		NotAfter:           notAfter,
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm: x509.ECDSAWithSHA256,
	}
	if mutateLeaf != nil {
		mutateLeaf(leafTemplate)
	}
	leafDER, _ := create(leafTemplate, intermediate, &leafKey.PublicKey, intermediateKey)
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	rootPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
	intermediatePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: intermediateDER})
	correctOrder := append(append([]byte(nil), intermediatePEM...), rootPEM...)
	return issueChain{
		result: &acme.IssueResult{
			CertPEM:       leafPEM,
			ChainPEM:      correctOrder,
			FullchainPEM:  append(append([]byte(nil), leafPEM...), correctOrder...),
			PrivateKeyPEM: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		},
		leafPEM: leafPEM,
	}
}

func TestValidateIssuedRejectsUnsafeLeafProfiles(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	t.Run("ca leaf", func(t *testing.T) {
		chain := makeIssueChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), func(c *x509.Certificate) {
			c.IsCA = true
			c.BasicConstraintsValid = true
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		})
		if _, _, err := validateIssued(chain.result, names, now); !errors.Is(err, certutil.ErrInvalid) {
			t.Fatalf("accepted a CA leaf: %v", err)
		}
	})

	t.Run("client auth only", func(t *testing.T) {
		chain := makeIssueChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		})
		if _, _, err := validateIssued(chain.result, names, now); !errors.Is(err, certutil.ErrInvalid) {
			t.Fatalf("accepted a client-auth-only leaf: %v", err)
		}
	})

	t.Run("server leaf still passes", func(t *testing.T) {
		chain := makeIssueChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), nil)
		leaf, fullchain, err := validateIssued(chain.result, names, now)
		if err != nil {
			t.Fatalf("rejected a valid leaf: %v", err)
		}
		if leaf.Subject.CommonName != names[0] || len(fullchain) == 0 {
			t.Fatalf("unexpected validation output: cn=%q", leaf.Subject.CommonName)
		}
	})
}

func TestValidateIssuedRejectsInconsistentFullchain(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}
	chain := makeIssueChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), nil)
	other := makeIssueChain(t, []string{"other.example"}, now.Add(-time.Hour), now.Add(24*time.Hour), nil)

	chain.result.FullchainPEM = append(append([]byte(nil), other.leafPEM...), chain.result.ChainPEM...)
	if _, _, err := validateIssued(chain.result, names, now); !errors.Is(err, certutil.ErrInvalid) {
		t.Fatalf("accepted a fullchain that starts with a different certificate: %v", err)
	}
}

func TestValidateIssuedRejectsWrongChainOrder(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}
	chain := makeIssueChain(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), nil)

	// Reverse the chain: the leaf must be checked against its direct issuer, not
	// against whatever certificate happens to be first.
	parsed, err := certutil.ParseChain(chain.result.ChainPEM)
	if err != nil || len(parsed) != 2 {
		t.Fatalf("parse fixture chain: %v", err)
	}
	reversed := append(
		append([]byte(nil), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: parsed[1].Raw})...),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: parsed[0].Raw})...,
	)
	chain.result.ChainPEM = reversed
	chain.result.FullchainPEM = append(append([]byte(nil), chain.leafPEM...), reversed...)
	if _, _, err := validateIssued(chain.result, names, now); err == nil {
		t.Fatal("accepted a chain whose first certificate is not the leaf issuer")
	}
}
