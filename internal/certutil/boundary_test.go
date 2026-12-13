package certutil

import (
	"errors"
	"strings"
	"testing"
)

// TestNormalizeNamesRejectsBoundaryInput pins the DNS-name rules at the
// issuance/persistence boundary. Every case here previously reached the ACME
// client or the repository: bad names either burned CA rate limits or were
// stored as certificate identifiers.
func TestNormalizeNamesRejectsBoundaryInput(t *testing.T) {
	tests := []struct {
		name  string
		input []string
	}{
		{"nil list", nil},
		{"empty list", []string{}},
		{"empty entry", []string{""}},
		{"whitespace only", []string{"   \t\n"}},
		{"leading dot", []string{".example.com"}},
		{"empty middle label", []string{"a..example.com"}},
		{"only dots", []string{"..."}},
		{"bare wildcard", []string{"*"}},
		{"wildcard with empty suffix", []string{"*."}},
		{"wildcard inside label", []string{"a*.example.com"}},
		{"two wildcards", []string{"*.*.example.com"}},
		{"space in label", []string{"bad domain.example"}},
		{"tab in label", []string{"bad\tdomain.example"}},
		{"newline in label", []string{"bad\n.example"}},
		{"nul in label", []string{"bad\x00.example"}},
		{"slash in name", []string{"example.com/admin"}},
		{"port suffix", []string{"example.com:443"}},
		{"underscore label", []string{"_acme-challenge.example.com"}},
		{"leading hyphen", []string{"-bad.example"}},
		{"trailing hyphen", []string{"bad-.example"}},
		{"label longer than 63", []string{strings.Repeat("a", 64) + ".example"}},
		{"name longer than 253", []string{strings.Repeat("a.", 127) + "example"}},
		{"ipv4 literal", []string{"192.0.2.1"}},
		{"ipv4 wildcard", []string{"*.192.0.2.1"}},
		{"ipv6 literal", []string{"2001:db8::1"}},
		{"empty entry among valid", []string{"example.com", ""}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeNames(tc.input)
			if err == nil {
				t.Fatalf("NormalizeNames(%q) = %v, want an error", tc.input, got)
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("NormalizeNames(%q) error = %v, want ErrInvalid", tc.input, err)
			}
		})
	}
}

func TestNormalizeNamesCanonicalizesValidInput(t *testing.T) {
	tests := []struct {
		name  string
		input []string
		want  string
	}{
		{"plain", []string{"example.com"}, "example.com"},
		{"case and trailing dot", []string{" Example.COM. "}, "example.com"},
		{"wildcard", []string{"*.Example.com."}, "*.example.com"},
		{"hyphenated label", []string{"a-b.example"}, "a-b.example"},
		{"numeric labels", []string{"1.2.3.example"}, "1.2.3.example"},
		{"idn", []string{"MÜNCHEN.example"}, "xn--mnchen-3ya.example"},
		{"idn wildcard", []string{"*.Bücher.example"}, "*.xn--bcher-kva.example"},
		{"deduplicate", []string{"example.com", "EXAMPLE.COM.", "www.example.com"}, "example.com,www.example.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeNames(tc.input)
			if err != nil {
				t.Fatalf("NormalizeNames(%q): %v", tc.input, err)
			}
			if strings.Join(got, ",") != tc.want {
				t.Fatalf("NormalizeNames(%q) = %v, want %q", tc.input, got, tc.want)
			}
		})
	}
}

// TestMatchNamesRejectsWildcardAndDuplicateConfusion proves that a certificate
// carrying a different SAN set (including duplicate SANs) is refused even
// though the requested name appears in it.
func TestMatchNamesRejectsWildcardAndDuplicateConfusion(t *testing.T) {
	tests := []struct {
		name      string
		leafNames []string
		requested []string
		wantErr   bool
	}{
		{"exact match", []string{"example.com", "www.example.com"}, []string{"www.example.com", "example.com"}, false},
		{"wildcard requested, exact leaf", []string{"www.example.com"}, []string{"*.example.com"}, true},
		{"exact requested, wildcard leaf", []string{"*.example.com"}, []string{"www.example.com"}, true},
		{"duplicate leaf SAN", []string{"example.com", "example.com"}, []string{"example.com"}, true},
		{"extra leaf SAN", []string{"example.com", "www.example.com"}, []string{"example.com"}, true},
		{"missing leaf SAN", []string{"example.com"}, []string{"example.com", "www.example.com"}, true},
		{"empty request with empty SANs", nil, nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			leaf, _, _ := testKeyAndCert(t, "example.com", tc.leafNames, 1)
			err := MatchNames(leaf, tc.requested, MatchOptions{})
			if tc.wantErr && err == nil {
				t.Fatalf("MatchNames(%v, %v) accepted a mismatch", tc.leafNames, tc.requested)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("MatchNames(%v, %v): %v", tc.leafNames, tc.requested, err)
			}
		})
	}
}

// TestParseChainBoundaryInput ensures malformed and empty chains are rejected
// rather than silently yielding a zero-length trust chain.
func TestParseChainBoundaryInput(t *testing.T) {
	_, certPEM, _ := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	bad := map[string][]byte{
		"nil":            nil,
		"garbage":        []byte("not a pem block"),
		"non-cert block": []byte("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"),
		"bad der":        []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"),
	}
	for name, data := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseChain(data); !errors.Is(err, ErrInvalid) {
				t.Fatalf("ParseChain(%q) error = %v, want ErrInvalid", data, err)
			}
		})
	}
	certs, err := ParseChain(certPEM)
	if err != nil || len(certs) != 1 {
		t.Fatalf("ParseChain(valid) = %v, %v", certs, err)
	}
}
