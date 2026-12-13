package certutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"
)

func testKeyAndCert(t *testing.T, cn string, dnsNames []string, serial int64) (*x509.Certificate, []byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     dnsNames,
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return leaf, certPEM, keyPEM
}

func TestNormalizeName(t *testing.T) {
	tests := map[string]string{
		" Example.COM. ": "example.com",
		"example.com":    "example.com",
		"*.Example.com.": "*.example.com",
	}
	for input, want := range tests {
		if got := NormalizeName(input); got != want {
			t.Fatalf("NormalizeName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNormalizeNames(t *testing.T) {
	got, err := NormalizeNames([]string{" Example.COM. ", "www.example.com", "example.com", "*.example.com"})
	if err != nil {
		t.Fatalf("NormalizeNames: %v", err)
	}
	want := []string{"example.com", "www.example.com", "*.example.com"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("names = %v, want %v", got, want)
	}

	idn, err := NormalizeNames([]string{"MÜNCHEN.example", "*.Bücher.example"})
	if err != nil {
		t.Fatalf("NormalizeNames IDN: %v", err)
	}
	wantIDN := []string{"xn--mnchen-3ya.example", "*.xn--bcher-kva.example"}
	if strings.Join(idn, ",") != strings.Join(wantIDN, ",") {
		t.Fatalf("idn names = %v, want %v", idn, wantIDN)
	}

	for _, bad := range [][]string{{}, {""}, {"*.*.example.com"}, {"a..b"}} {
		_, err := NormalizeNames(bad)
		if err == nil {
			t.Fatalf("NormalizeNames(%v): expected error", bad)
		}
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("NormalizeNames(%v) error = %v, want ErrInvalid", bad, err)
		}
	}
}

func TestNormalizeNamesBoundaries(t *testing.T) {
	longLabel := strings.Repeat("a", 63)
	tooLongLabel := strings.Repeat("a", 64)
	maxName := strings.Join([]string{longLabel, longLabel, longLabel, strings.Repeat("a", 61)}, ".")
	if len(maxName) != 253 {
		t.Fatalf("test name length = %d, want 253", len(maxName))
	}
	tooLongName := maxName + "b"

	valid := []string{
		"example.com",
		"localhost",
		"*.example.com",
		longLabel + ".example.com",
		maxName,
		"a-b.example.com",
		"xn--mnchen-3ya.example",
	}
	for _, name := range valid {
		if _, err := NormalizeNames([]string{name}); err != nil {
			t.Fatalf("NormalizeNames(%q): %v", name, err)
		}
	}

	invalid := map[string]string{
		"empty label":         "a..b",
		"leading dot":         ".example.com",
		"double trailing dot": "example.com..",
		"overlong label":      tooLongLabel + ".example.com",
		"overlong name":       tooLongName,
		"control character":   "exa\nmple.com",
		"nul byte":            "a\x00b.example.com",
		"space":               "exa mple.com",
		"underscore":          "_acme-challenge.example.com",
		"leading hyphen":      "-bad.example.com",
		"trailing hyphen":     "bad-.example.com",
		"wildcard in middle":  "foo.*.example.com",
		"double wildcard":     "*.*.example.com",
		"bare wildcard":       "*.",
	}
	for label, name := range invalid {
		t.Run(label, func(t *testing.T) {
			if _, err := NormalizeNames([]string{name}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("NormalizeNames(%q) error = %v, want ErrInvalid", name, err)
			}
		})
	}

	atLimit := make([]string, maxDNSNames)
	for i := range atLimit {
		atLimit[i] = fmt.Sprintf("host-%03d.example.com", i)
	}
	if _, err := NormalizeNames(atLimit); err != nil {
		t.Fatalf("NormalizeNames(%d names): %v", len(atLimit), err)
	}
	if _, err := NormalizeNames(append(atLimit, "one-too-many.example.com")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NormalizeNames(%d names) error = %v, want ErrInvalid", len(atLimit)+1, err)
	}
}

func TestMatchNamesRejectsSeparatorAliasing(t *testing.T) {
	// Joining sorted SANs with a NUL separator would make these lists
	// indistinguishable; element-wise comparison must reject them.
	leaf := &x509.Certificate{DNSNames: []string{"a\x00b"}}
	if err := MatchNames(leaf, []string{"a", "b"}, MatchOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("MatchNames collision error = %v, want ErrInvalid", err)
	}
	if err := MatchNames(leaf, []string{"a\x00b"}, MatchOptions{}); err != nil {
		t.Fatalf("exact SAN match: %v", err)
	}
}

func TestContainsNameAndIsASCII(t *testing.T) {
	names := []string{"example.com", "*.example.com"}
	if !ContainsName(names, "*.example.com") {
		t.Fatal("ContainsName missed exact match")
	}
	if ContainsName(names, "www.example.com") {
		t.Fatal("ContainsName matched a non-member")
	}
	if !IsASCII("example.com") || IsASCII("münchen.example") {
		t.Fatal("IsASCII returned an unexpected result")
	}
}

func TestParseLeaf(t *testing.T) {
	_, certPEM, _ := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	leaf, err := ParseLeaf(certPEM)
	if err != nil {
		t.Fatalf("ParseLeaf: %v", err)
	}
	if leaf.Subject.CommonName != "example.com" {
		t.Fatalf("CN = %q", leaf.Subject.CommonName)
	}

	for _, bad := range [][]byte{nil, []byte("not pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")})} {
		if _, err := ParseLeaf(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ParseLeaf(%q) error = %v, want ErrInvalid", bad, err)
		}
	}
}

func TestParseChain(t *testing.T) {
	_, certPEM, keyPEM := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	chain := append(append([]byte(nil), certPEM...), certPEM...)
	certs, err := ParseChain(chain)
	if err != nil {
		t.Fatalf("ParseChain: %v", err)
	}
	if len(certs) != 2 {
		t.Fatalf("certificates = %d, want 2", len(certs))
	}
	// A chain must not smuggle non-certificate blocks: chain.pem is distributed
	// verbatim to agents, so an embedded private key would be a leak.
	mixed := append(append([]byte(nil), keyPEM...), certPEM...)
	if _, err := ParseChain(mixed); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseChain(key+cert) error = %v, want ErrInvalid", err)
	}
	if _, err := ParseChain(keyPEM); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseChain(key) error = %v, want ErrInvalid", err)
	}
	trailing := append(append([]byte(nil), certPEM...), []byte("garbage")...)
	if _, err := ParseChain(trailing); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseChain(trailing) error = %v, want ErrInvalid", err)
	}
	if _, err := ParseChain([]byte(" \n\t")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseChain(empty) error = %v, want ErrInvalid", err)
	}
}

func TestParseAndMatchPrivateKey(t *testing.T) {
	leaf, _, keyPEM := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	key, err := ParsePrivateKey(keyPEM)
	if err != nil {
		t.Fatalf("ParsePrivateKey: %v", err)
	}
	if err := MatchPrivateKey(key, leaf); err != nil {
		t.Fatalf("MatchPrivateKey: %v", err)
	}

	otherLeaf, _, _ := testKeyAndCert(t, "other.example", []string{"other.example"}, 2)
	if err := MatchPrivateKey(key, otherLeaf); !errors.Is(err, ErrInvalid) {
		t.Fatalf("MatchPrivateKey mismatch error = %v, want ErrInvalid", err)
	}
	if _, err := ParsePrivateKey([]byte("not pem")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParsePrivateKey(bad) error = %v, want ErrInvalid", err)
	}
}

func TestMatchNamesOptions(t *testing.T) {
	leaf, _, _ := testKeyAndCert(t, "example.com", []string{"Example.COM."}, 1)

	if err := MatchNames(leaf, []string{"example.com"}, MatchOptions{NormalizeLeafNames: true}); err != nil {
		t.Fatalf("normalised match: %v", err)
	}
	if err := MatchNames(leaf, []string{"example.com"}, MatchOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("raw match error = %v, want ErrInvalid", err)
	}

	cnLeaf, _, _ := testKeyAndCert(t, "Example.COM", []string{"example.com"}, 2)
	if err := MatchNames(cnLeaf, nil, MatchOptions{UseCommonName: true}); err != nil {
		t.Fatalf("common-name match: %v", err)
	}
	if err := MatchNames(cnLeaf, nil, MatchOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing common-name fallback error = %v, want ErrInvalid", err)
	}
}

func TestFingerprintStable(t *testing.T) {
	leaf, _, _ := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	first := Fingerprint(leaf)
	second := Fingerprint(leaf)
	if first == "" || first != second {
		t.Fatalf("fingerprint = %q, second = %q", first, second)
	}
	if len(first) != 64 {
		t.Fatalf("fingerprint length = %d, want 64", len(first))
	}
}
