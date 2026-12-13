package certutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"math/big"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TestNormalizeNamesRejectsUnsafeInputs covers the hostile names that used to
// pass through the shared normaliser: control characters, path separators,
// IP literals, over-long labels/names, misplaced wildcards, and non-LDH bytes.
func TestNormalizeNamesRejectsUnsafeInputs(t *testing.T) {
	longLabel := strings.Repeat("a", 64)
	longName := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." +
		strings.Repeat("c", 63) + "." + strings.Repeat("d", 62) // 254 bytes
	tests := map[string][]string{
		"nul byte":          {"exa\x00mple.com"},
		"tab":               {"exa\tmple.com"},
		"space":             {"exa mple.com"},
		"slash":             {"hello/world.example"},
		"backslash":         {`hello\world.example`},
		"underscore":        {"_dmarc.example.com"},
		"percent escape":    {"ex%41mple.com"},
		"ipv4 literal":      {"1.2.3.4"},
		"ipv6 literal":      {"2001:db8::1"},
		"leading hyphen":    {"-bad.example.com"},
		"trailing hyphen":   {"bad-.example.com"},
		"label too long":    {longLabel + ".example.com"},
		"name too long":     {longName},
		"wildcard alone":    {"*"},
		"wildcard no label": {"*."},
		"embedded wildcard": {"exa*mple.com"},
		"middle wildcard":   {"foo.*.example.com"},
		"double wildcard":   {"*.*.example.com"},
		"empty label":       {"foo..example.com"},
		"leading dot":       {".example.com"},
		"double trailing":   {"example.com.."},
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			if got, err := NormalizeNames(input); err == nil {
				t.Fatalf("NormalizeNames(%q) = %v, want error", input, got)
			}
		})
	}
}

// TestNormalizeNamesLengthBoundaries pins the accepting edges of the DNS
// length limits so a future tightening is a conscious decision.
func TestNormalizeNamesLengthBoundaries(t *testing.T) {
	label63 := strings.Repeat("a", 63)
	name253 := label63 + "." + label63 + "." + label63 + "." + strings.Repeat("d", 61)
	if len(name253) != 253 {
		t.Fatalf("fixture length = %d, want 253", len(name253))
	}
	for _, name := range []string{
		label63 + ".example.com",
		name253,
		"*.example.com",
		"xn--mnchen-3ya.example",
	} {
		if _, err := NormalizeNames([]string{name}); err != nil {
			t.Fatalf("NormalizeNames(%q): unexpected error: %v", name, err)
		}
	}
}

// TestNormalizeNamesWildcardBoundary asserts wildcard handling after IDNA
// conversion, where a mapped label could otherwise slip a wildcard through.
func TestNormalizeNamesWildcardBoundary(t *testing.T) {
	got, err := NormalizeNames([]string{"*.Bücher.example"})
	if err != nil {
		t.Fatalf("wildcard IDN: %v", err)
	}
	if len(got) != 1 || got[0] != "*.xn--bcher-kva.example" {
		t.Fatalf("wildcard IDN = %v", got)
	}
	// A full-width asterisk is not the ASCII wildcard; it must either be
	// rejected or stay a literal label, never become "*".
	if out, err := NormalizeNames([]string{"＊.example.com"}); err == nil {
		if strings.HasPrefix(out[0], "*.") {
			t.Fatalf("full-width asterisk became a wildcard: %v", out)
		}
	}
}

// TestMatchNamesRejectsUnrequestedSANTypes covers the mixed-SAN case: the SAN
// set the caller requested is DNS-only, so an IP, email, or URI SAN is an
// unexpected identity and must fail validation.
func TestMatchNamesRejectsUnrequestedSANTypes(t *testing.T) {
	uri, err := url.Parse("spiffe://example.com/service")
	if err != nil {
		t.Fatalf("parse uri: %v", err)
	}
	tests := map[string]*x509.Certificate{
		"ip": {
			DNSNames:    []string{"example.com"},
			IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("2001:db8::1")},
		},
		"email": {
			DNSNames:       []string{"example.com"},
			EmailAddresses: []string{"admin@example.com"},
		},
		"uri": {
			DNSNames: []string{"example.com"},
			URIs:     []*url.URL{uri},
		},
	}
	for name, leaf := range tests {
		t.Run(name, func(t *testing.T) {
			if err := MatchNames(leaf, []string{"example.com"}, MatchOptions{}); err == nil {
				t.Fatal("accepted a certificate with an unrequested SAN type")
			}
		})
	}
}

// TestMatchNamesDuplicateAndCollision covers duplicate SANs and the separator
// collision that a joined-string comparison allowed.
func TestMatchNamesDuplicateAndCollision(t *testing.T) {
	t.Run("duplicate leaf SAN", func(t *testing.T) {
		leaf := &x509.Certificate{DNSNames: []string{"example.com", "example.com"}}
		if err := MatchNames(leaf, []string{"example.com"}, MatchOptions{}); err == nil {
			t.Fatal("accepted a leaf with a duplicated SAN")
		}
	})
	t.Run("nul separator collision", func(t *testing.T) {
		// Joining with "\x00" made ["foo", "bar\x00baz"] compare equal to
		// ["foo\x00bar", "baz"]. The sets are different identities.
		leaf := &x509.Certificate{DNSNames: []string{"foo\x00bar", "baz"}}
		if err := MatchNames(leaf, []string{"foo", "bar\x00baz"}, MatchOptions{}); err == nil {
			t.Fatal("NUL separator collision made different SAN sets compare equal")
		}
	})
}

// TestValidateLeafStructuralChecks covers CA-in-leaf, empty validity, and
// unusable extended key usage.
func TestValidateLeafStructuralChecks(t *testing.T) {
	now := time.Now().UTC()
	valid := func() *x509.Certificate {
		return &x509.Certificate{
			SerialNumber: big.NewInt(1),
			DNSNames:     []string{"example.com"},
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(time.Hour),
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			PublicKey:    &ecdsa.PublicKey{Curve: elliptic.P256()},
		}
	}
	if err := ValidateLeaf(valid(), now, 0); err != nil {
		t.Fatalf("rejected a well-formed leaf: %v", err)
	}
	if err := ValidateLeaf(&x509.Certificate{}, now, 0); err == nil {
		t.Fatal("accepted a nil-equivalent leaf")
	}
	cases := map[string]*x509.Certificate{
		"ca leaf":           {SerialNumber: big.NewInt(1), IsCA: true, NotBefore: now, NotAfter: now.Add(time.Hour)},
		"cert sign usage":   {SerialNumber: big.NewInt(1), KeyUsage: x509.KeyUsageCertSign, NotBefore: now, NotAfter: now.Add(time.Hour)},
		"empty window":      {SerialNumber: big.NewInt(1), NotBefore: now, NotAfter: now},
		"client auth only":  {SerialNumber: big.NewInt(1), NotBefore: now, NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}},
		"code signing only": {SerialNumber: big.NewInt(1), NotBefore: now, NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}},
	}
	for name, leaf := range cases {
		t.Run(name, func(t *testing.T) {
			if err := ValidateLeaf(leaf, now, 0); err == nil {
				t.Fatal("accepted a leaf that cannot serve TLS")
			}
		})
	}
	// No EKU extension means all usages are allowed by RFC 5280.
	noEKU := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now, NotAfter: now.Add(time.Hour)}
	if err := ValidateLeaf(noEKU, now, 0); err != nil {
		t.Fatalf("rejected a leaf without an EKU extension: %v", err)
	}
}

// TestParsePEMRejectsTruncationAndAbuse covers truncated PEM, trailing
// non-certificate data, oversized input, and unbounded chains.
func TestParsePEMRejectsTruncationAndAbuse(t *testing.T) {
	_, certPEM, keyPEM := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)

	if _, err := ParseLeaf(append(append([]byte(nil), certPEM...), []byte("garbage")...)); err == nil {
		t.Fatal("accepted a leaf with trailing garbage")
	}
	if _, err := ParseLeaf(certPEM[:len(certPEM)/2]); err == nil {
		t.Fatal("accepted a truncated leaf PEM")
	}
	if _, err := ParseLeaf(append(append([]byte(nil), certPEM...), keyPEM...)); err == nil {
		t.Fatal("accepted a leaf followed by a private key block")
	}
	// ParseLeaf is deliberately single-certificate; fullchains must be split.
	if _, err := ParseLeaf(append(append([]byte(nil), certPEM...), certPEM...)); err == nil {
		t.Fatal("accepted a fullchain as a single leaf")
	}

	truncatedChain := append(append([]byte(nil), certPEM...), certPEM[:len(certPEM)/2]...)
	if _, err := ParseChain(truncatedChain); err == nil {
		t.Fatal("accepted a chain with a truncated trailing block")
	}
	if _, err := ParseChain(append(append([]byte(nil), certPEM...), []byte("not pem")...)); err == nil {
		t.Fatal("accepted a chain with trailing non-PEM data")
	}
	manyCerts := make([]byte, 0, len(certPEM)*(MaxChainCertificates+1))
	for i := 0; i <= MaxChainCertificates; i++ {
		manyCerts = append(manyCerts, certPEM...)
	}
	if _, err := ParseChain(manyCerts); err == nil {
		t.Fatal("accepted a chain above the certificate count limit")
	}

	oversized := make([]byte, MaxPEMInputSize+1)
	if _, err := ParseLeaf(oversized); err == nil {
		t.Fatal("accepted an oversized leaf PEM")
	}
	if _, err := ParseChain(oversized); err == nil {
		t.Fatal("accepted an oversized chain PEM")
	}
	if _, err := ParsePrivateKey(oversized); err == nil {
		t.Fatal("accepted an oversized private key PEM")
	}
}
