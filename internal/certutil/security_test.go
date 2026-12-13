package certutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestNormalizeNamesRejectsMalformedInputs(t *testing.T) {
	overlongLabel := strings.Repeat("a", maxLabelLength+1) + ".example.com"
	overlongName := strings.Repeat("a.", 127) + "com"
	cases := map[string]string{
		"nul byte":            "exa\x00mple.com",
		"tab":                 "exa\tmple.com",
		"space":               "exa mple.com",
		"slash":               "hello/world",
		"percent escape":      "ex%41mple.com",
		"underscore":          "_dmarc.example.com",
		"ipv4 literal":        "1.2.3.4",
		"ipv6 literal":        "2001:db8::1",
		"leading hyphen":      "-bad.example.com",
		"trailing hyphen":     "bad-.example.com",
		"overlong label":      overlongLabel,
		"overlong name":       overlongName,
		"empty wildcard base": "*.",
		"bare wildcard":       "*",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := NormalizeNames([]string{input})
			if err == nil {
				t.Fatalf("NormalizeNames(%q) = %v, want error", input, got)
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("NormalizeNames(%q) error = %v, want ErrInvalid", input, err)
			}
		})
	}
}

func TestNormalizeNamesAcceptsValidBoundaries(t *testing.T) {
	maxLabel := strings.Repeat("a", maxLabelLength) + ".com"
	maxName := strings.Join([]string{
		strings.Repeat("a", maxLabelLength),
		strings.Repeat("b", maxLabelLength),
		strings.Repeat("c", maxLabelLength),
		strings.Repeat("d", maxNameLength-3*(maxLabelLength+1)),
	}, ".")
	if len(maxName) != maxNameLength {
		t.Fatalf("test fixture length = %d, want %d", len(maxName), maxNameLength)
	}
	for _, input := range []string{
		maxLabel,
		maxName,
		"*.example.com",
		"Example.COM.",
		"1.2.3.4.example.com",
		"xn--mnchen-3ya.example",
		"localhost",
	} {
		if _, err := NormalizeNames([]string{input}); err != nil {
			t.Fatalf("NormalizeNames(%q) = %v, want success", input, err)
		}
	}
}

func TestMatchNamesIsSeparatorCollisionSafe(t *testing.T) {
	leaf := makeProfileCert(t, func(c *x509.Certificate) {
		c.DNSNames = []string{"a.com", "b\x00c.com"}
	})
	// Joining with NUL used to make these two different sets compare equal.
	if err := MatchNames(leaf, []string{"a.com\x00b", "c.com"}, MatchOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("MatchNames collision error = %v, want ErrInvalid", err)
	}
	if err := MatchNames(leaf, []string{"a.com", "b\x00c.com"}, MatchOptions{}); err != nil {
		t.Fatalf("MatchNames exact match: %v", err)
	}
}

func TestMatchNamesDuplicateAndWildcardBoundaries(t *testing.T) {
	duplicate := makeProfileCert(t, func(c *x509.Certificate) {
		c.DNSNames = []string{"example.com", "example.com"}
	})
	if err := MatchNames(duplicate, []string{"example.com"}, MatchOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate SAN error = %v, want ErrInvalid", err)
	}

	wildcard := makeProfileCert(t, func(c *x509.Certificate) {
		c.DNSNames = []string{"*.example.com"}
	})
	if err := MatchNames(wildcard, []string{"*.example.com"}, MatchOptions{}); err != nil {
		t.Fatalf("wildcard exact match: %v", err)
	}
	if err := MatchNames(wildcard, []string{"www.example.com"}, MatchOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("wildcard vs concrete error = %v, want ErrInvalid", err)
	}

	extra := makeProfileCert(t, func(c *x509.Certificate) {
		c.DNSNames = []string{"example.com", "attacker.example"}
	})
	if err := MatchNames(extra, []string{"example.com"}, MatchOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("extra SAN error = %v, want ErrInvalid", err)
	}
}

func TestParseLeafRejectsBundlesAndTrailingData(t *testing.T) {
	_, certPEM, keyPEM := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	if _, err := ParseLeaf(certPEM); err != nil {
		t.Fatalf("ParseLeaf(valid): %v", err)
	}
	cases := map[string][]byte{
		"two certificates": append(append([]byte(nil), certPEM...), certPEM...),
		"trailing garbage": append(append([]byte(nil), certPEM...), []byte("garbage")...),
		"leading garbage":  append([]byte("garbage\n"), certPEM...),
		"private key":      keyPEM,
		"empty":            nil,
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseLeaf(input); !errors.Is(err, ErrInvalid) {
				t.Fatalf("ParseLeaf error = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestParseChainBoundsAndStrictness(t *testing.T) {
	_, certPEM, _ := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	atLimit := strings.Repeat(string(certPEM), maxChainCertificates)
	certs, err := ParseChain([]byte(atLimit))
	if err != nil {
		t.Fatalf("ParseChain(%d certs): %v", maxChainCertificates, err)
	}
	if len(certs) != maxChainCertificates {
		t.Fatalf("certificates = %d, want %d", len(certs), maxChainCertificates)
	}
	overLimit := strings.Repeat(string(certPEM), maxChainCertificates+1)
	if _, err := ParseChain([]byte(overLimit)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseChain over limit error = %v, want ErrInvalid", err)
	}
}

func TestParsePrivateKeyRejectsWrongBlocks(t *testing.T) {
	_, certPEM, keyPEM := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	if _, err := ParsePrivateKey(keyPEM); err != nil {
		t.Fatalf("ParsePrivateKey(valid): %v", err)
	}
	if _, err := ParsePrivateKey(certPEM); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParsePrivateKey(cert) error = %v, want ErrInvalid", err)
	}
	if _, err := ParsePrivateKey(append(append([]byte(nil), keyPEM...), []byte("junk")...)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParsePrivateKey(trailing) error = %v, want ErrInvalid", err)
	}
}

func TestValidateLeafProfile(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*x509.Certificate)
		wantErr bool
	}{
		{name: "server leaf", mutate: func(*x509.Certificate) {}},
		{name: "no EKU is unrestricted", mutate: func(c *x509.Certificate) {
			c.ExtKeyUsage = nil
		}},
		{name: "any EKU", mutate: func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageAny}
		}},
		{name: "CA certificate", mutate: func(c *x509.Certificate) {
			c.IsCA = true
			c.BasicConstraintsValid = true
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		}, wantErr: true},
		{name: "certSign usage without CA", mutate: func(c *x509.Certificate) {
			c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
		}, wantErr: true},
		{name: "missing key usage", mutate: func(c *x509.Certificate) {
			c.KeyUsage = 0
		}, wantErr: true},
		{name: "clientAuth only", mutate: func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		}, wantErr: true},
		{name: "unknown EKU", mutate: func(c *x509.Certificate) {
			c.UnknownExtKeyUsage = []asn1.ObjectIdentifier{{1, 2, 3, 4}}
		}, wantErr: true},
		{name: "IP SAN", mutate: func(c *x509.Certificate) {
			c.IPAddresses = []net.IP{net.ParseIP("10.0.0.1")}
		}, wantErr: true},
		{name: "email SAN", mutate: func(c *x509.Certificate) {
			c.EmailAddresses = []string{"ops@example.com"}
		}, wantErr: true},
		{name: "URI SAN", mutate: func(c *x509.Certificate) {
			uri, err := url.Parse("spiffe://example.com/workload")
			if err != nil {
				panic(err)
			}
			c.URIs = []*url.URL{uri}
		}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			leaf := makeProfileCert(t, tc.mutate)
			err := ValidateLeafProfile(leaf)
			if tc.wantErr && err == nil {
				t.Fatal("ValidateLeafProfile accepted a forbidden profile")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateLeafProfile rejected a valid profile: %v", err)
			}
		})
	}
}

func makeProfileCert(t *testing.T, mutate func(*x509.Certificate)) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(7),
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
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return leaf
}

// TestParseLeafRejectsMalformedPEM covers empty, truncated, and non-PEM input.
func TestParseLeafRejectsMalformedPEM(t *testing.T) {
	_, certPEM, _ := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	block, _ := pem.Decode(certPEM)
	truncated := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: block.Bytes[:len(block.Bytes)/2]})
	for _, input := range [][]byte{nil, []byte("not pem"), truncated} {
		if _, err := ParseLeaf(input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ParseLeaf(%q) error = %v, want ErrInvalid", input, err)
		}
	}
}
