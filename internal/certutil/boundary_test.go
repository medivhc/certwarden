package certutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

// certWithProfile builds a self-signed certificate from tmpl so profile checks
// can be exercised with arbitrary BasicConstraints/KeyUsage/ExtKeyUsage.
func certWithProfile(t *testing.T, tmpl *x509.Certificate) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	if tmpl.SerialNumber == nil {
		tmpl.SerialNumber = big.NewInt(1)
	}
	if tmpl.NotBefore.IsZero() {
		tmpl.NotBefore = time.Now().Add(-time.Hour)
	}
	if tmpl.NotAfter.IsZero() {
		tmpl.NotAfter = time.Now().Add(time.Hour)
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

func TestNormalizeNamesRejectsMalformedIdentifiers(t *testing.T) {
	overlongLabel := strings.Repeat("a", maxDNSLabelLength+1) + ".example.com"
	overlongName := strings.Join([]string{
		strings.Repeat("a", maxDNSLabelLength),
		strings.Repeat("b", maxDNSLabelLength),
		strings.Repeat("c", maxDNSLabelLength),
		strings.Repeat("d", maxDNSLabelLength),
	}, ".")
	tooLongName := strings.Join([]string{
		strings.Repeat("a", maxDNSLabelLength),
		strings.Repeat("b", maxDNSLabelLength),
		strings.Repeat("c", maxDNSLabelLength),
		strings.Repeat("d", 62),
	}, ".")

	cases := map[string]string{
		"nul byte":            "exa\x00mple.com",
		"tab":                 "exa\tmple.com",
		"space":               "exa mple.com",
		"inner newline":       "exa\nmple.com",
		"over-long label":     overlongLabel,
		"over-long name":      tooLongName,
		"wildcard at tld":     "*.com",
		"inner wildcard":      "a.*.example.com",
		"bare wildcard":       "*",
		"path separator":      "hello/world",
		"percent escape":      "ex%41mple.com",
		"ipv4 literal":        "192.0.2.10",
		"ipv6 literal":        "2001:db8::1",
		"leading hyphen":      "-example.com",
		"trailing hyphen":     "example-.com",
		"empty label":         "a..b",
		"leading dot":         ".example.com",
		"double trailing dot": "example.com..",
	}
	if len(overlongName) <= maxDNSNameLength {
		t.Fatalf("test fixture %q is only %d bytes", overlongName, len(overlongName))
	}
	if len(tooLongName) <= maxDNSNameLength {
		t.Fatalf("test fixture %q is only %d bytes", tooLongName, len(tooLongName))
	}
	for name, input := range cases {
		got, err := NormalizeNames([]string{input})
		if err == nil {
			t.Errorf("%s: NormalizeNames(%q) = %v, want error", name, input, got)
			continue
		}
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: NormalizeNames(%q) error = %v, want ErrInvalid", name, input, err)
		}
	}
}

func TestNormalizeNamesAcceptsBoundaryValues(t *testing.T) {
	maxLabel := strings.Repeat("a", maxDNSLabelLength)
	maxName := strings.Join([]string{
		strings.Repeat("a", maxDNSLabelLength),
		strings.Repeat("b", maxDNSLabelLength),
		strings.Repeat("c", maxDNSLabelLength),
		strings.Repeat("d", maxDNSNameLength-3*maxDNSLabelLength-3),
	}, ".")
	if len(maxName) != maxDNSNameLength {
		t.Fatalf("test fixture is %d bytes, want %d", len(maxName), maxDNSNameLength)
	}

	valid := []string{maxLabel + ".example.com", maxName, "*.co.uk", "_dmarc.example.com", "xn--mnchen-3ya.example"}
	for _, input := range valid {
		got, err := NormalizeNames([]string{input})
		if err != nil {
			t.Fatalf("NormalizeNames(%q) rejected a valid name: %v", input, err)
		}
		if len(got) != 1 || got[0] != input {
			t.Fatalf("NormalizeNames(%q) = %v", input, got)
		}
	}

	// Duplicates (including different casing and trailing dots) collapse to one
	// entry, and the wildcard form is preserved.
	got, err := NormalizeNames([]string{"Example.COM", "example.com.", "*.Example.com", "*.example.com"})
	if err != nil {
		t.Fatalf("NormalizeNames dedupe: %v", err)
	}
	want := []string{"example.com", "*.example.com"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("names = %v, want %v", got, want)
	}
}

func TestMatchNamesComparesExactSANSets(t *testing.T) {
	leaf := certWithProfile(t, &x509.Certificate{
		DNSNames: []string{"a.com", "b\x00c.com"},
	})
	// Joining SANs with a separator would make these two different sets compare
	// equal: "a.com\x00b" + "\x00" + "c.com" == "a.com" + "\x00" + "b\x00c.com".
	if err := MatchNames(leaf, []string{"a.com\x00b", "c.com"}, MatchOptions{}); err == nil {
		t.Fatal("MatchNames accepted SAN sets that only collide through the NUL separator")
	}
	if err := MatchNames(leaf, []string{"a.com"}, MatchOptions{}); err == nil {
		t.Fatal("MatchNames accepted a requested subset")
	}
	if err := MatchNames(leaf, []string{"a.com", "b\x00c.com", "d.com"}, MatchOptions{}); err == nil {
		t.Fatal("MatchNames accepted a requested superset")
	}
	if err := MatchNames(leaf, []string{"a.com", "a.com"}, MatchOptions{}); err == nil {
		t.Fatal("MatchNames accepted a duplicated request")
	}
	if err := MatchNames(leaf, []string{"b\x00c.com", "a.com"}, MatchOptions{}); err != nil {
		t.Fatalf("MatchNames rejected the same set in a different order: %v", err)
	}
}

func TestValidateLeafProfile(t *testing.T) {
	cases := []struct {
		name    string
		tmpl    *x509.Certificate
		wantErr bool
	}{
		{
			name: "server leaf",
			tmpl: &x509.Certificate{
				KeyUsage:    x509.KeyUsageDigitalSignature,
				ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			},
		},
		{
			name: "rsa key encipherment leaf",
			tmpl: &x509.Certificate{
				KeyUsage:    x509.KeyUsageKeyEncipherment,
				ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			},
		},
		{
			name: "no usage extensions",
			tmpl: &x509.Certificate{},
		},
		{
			name: "any extended key usage",
			tmpl: &x509.Certificate{
				KeyUsage:    x509.KeyUsageDigitalSignature,
				ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
			},
		},
		{
			name: "ca certificate",
			tmpl: &x509.Certificate{
				IsCA:                  true,
				BasicConstraintsValid: true,
				KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
			},
			wantErr: true,
		},
		{
			name: "cert sign usage without basic constraints",
			tmpl: &x509.Certificate{
				KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
			},
			wantErr: true,
		},
		{
			name: "client auth only",
			tmpl: &x509.Certificate{
				KeyUsage:    x509.KeyUsageDigitalSignature,
				ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			},
			wantErr: true,
		},
		{
			name: "crl sign only",
			tmpl: &x509.Certificate{
				KeyUsage: x509.KeyUsageCRLSign,
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		leaf := certWithProfile(t, tc.tmpl)
		err := ValidateLeafProfile(leaf)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%s: ValidateLeafProfile accepted an unsafe leaf", tc.name)
			} else if !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: error = %v, want ErrInvalid", tc.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: ValidateLeafProfile rejected a valid leaf: %v", tc.name, err)
		}
	}
	if err := ValidateLeafProfile(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ValidateLeafProfile(nil) = %v, want ErrInvalid", err)
	}
}

func TestCheckFullchainLeaf(t *testing.T) {
	leaf := certWithProfile(t, &x509.Certificate{DNSNames: []string{"example.com"}})
	other := certWithProfile(t, &x509.Certificate{DNSNames: []string{"other.example"}})
	encode := func(c *x509.Certificate) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	fullchain := append(append([]byte(nil), encode(leaf)...), encode(other)...)
	if err := CheckFullchainLeaf(fullchain, leaf); err != nil {
		t.Fatalf("CheckFullchainLeaf rejected a matching fullchain: %v", err)
	}
	mismatched := append(append([]byte(nil), encode(other)...), encode(leaf)...)
	if err := CheckFullchainLeaf(mismatched, leaf); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CheckFullchainLeaf(mismatched) = %v, want ErrInvalid", err)
	}
	if err := CheckFullchainLeaf([]byte("not pem"), leaf); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CheckFullchainLeaf(garbage) = %v, want ErrInvalid", err)
	}
}
