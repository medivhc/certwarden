// Package certutil contains the DNS-name and X.509 checks shared by the ACME
// issuer and the certificate repository. Keeping them in one place guarantees
// that a certificate accepted at issuance is validated with the same rules when
// it is persisted.
package certutil

import (
	"bytes"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"

	"golang.org/x/net/idna"
)

// DNS identifier limits from RFC 1035 §2.3.4, also enforced by ACME servers.
const (
	maxDNSNameLength  = 253
	maxDNSLabelLength = 63
)

// ErrInvalid marks malformed DNS names or certificate material. Callers can
// use errors.Is to classify a validation failure without matching error text.
var ErrInvalid = errors.New("invalid certificate material")

// invalidError carries a caller-facing message while still classifying the
// failure as ErrInvalid. This keeps the historical message text (no sentinel
// prefix) for both the ACME and certrepo boundaries.
type invalidError struct {
	msg string
}

func (e *invalidError) Error() string { return e.msg }

func (e *invalidError) Unwrap() error { return ErrInvalid }

func invalidf(format string, args ...any) error {
	return &invalidError{msg: fmt.Sprintf(format, args...)}
}

// NormalizeName lower-cases a DNS name, trims surrounding whitespace, and
// removes a single trailing dot.
func NormalizeName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

// NormalizeNames canonicalises, validates, and de-duplicates a list of DNS
// names. Wildcards are allowed only as a leading "*." label of a multi-label
// name, and internationalised names are converted to their ASCII form. Names
// that an ACME server would refuse (NUL/control bytes, spaces, over-long
// labels, IP literals) are rejected here so they never reach the wire or the
// database.
func NormalizeNames(names []string) ([]string, error) {
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := NormalizeName(raw)
		if name == "" {
			return nil, invalidf("empty domain name")
		}
		// IDNA conversion must precede the character checks: internationalised
		// input is legal only in its punycode form.
		if !IsASCII(name) {
			ascii, err := idna.ToASCII(name)
			if err != nil {
				return nil, invalidf("invalid domain %q: %v", raw, err)
			}
			name = NormalizeName(ascii)
		}
		if err := validateDNSName(name); err != nil {
			return nil, invalidf("invalid domain %q: %v", raw, err)
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil, invalidf("no domain names requested")
	}
	return out, nil
}

// validateDNSName enforces the structural rules an ACME server applies to a
// DNS identifier. It runs on the already-normalised (lower-case, ASCII,
// dot-trimmed) name.
func validateDNSName(name string) error {
	if len(name) > maxDNSNameLength {
		return fmt.Errorf("name is %d bytes, limit is %d", len(name), maxDNSNameLength)
	}
	host := name
	if strings.HasPrefix(host, "*.") {
		host = strings.TrimPrefix(host, "*.")
		if !strings.Contains(host, ".") {
			return errors.New("wildcard name needs at least two labels")
		}
	}
	if strings.Contains(host, "*") {
		return errors.New("wildcard is only allowed as the left-most label")
	}
	if net.ParseIP(host) != nil {
		return errors.New("IP literals are not DNS names")
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" {
			return errors.New("empty label")
		}
		if len(label) > maxDNSLabelLength {
			return fmt.Errorf("label is %d bytes, limit is %d", len(label), maxDNSLabelLength)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("label must not start or end with a hyphen")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			// Underscores are tolerated for internal names; everything else
			// outside the hostname alphabet is rejected.
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
				continue
			}
			return fmt.Errorf("label contains illegal byte %q", c)
		}
	}
	return nil
}

// IsASCII reports whether s contains only 7-bit bytes.
func IsASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// ContainsName reports whether names contains want exactly.
func ContainsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

// ParseLeaf decodes the first PEM block and parses it as an X.509 certificate.
func ParseLeaf(certPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, invalidf("leaf is not a PEM certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, invalidf("parse leaf: %v", err)
	}
	return leaf, nil
}

// ParseChain decodes every CERTIFICATE block in chainPEM, ignoring other PEM
// block types.
func ParseChain(chainPEM []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	rest := chainPEM
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = remaining
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, invalidf("parse chain: %v", err)
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, invalidf("chain contains no certificates")
	}
	return certs, nil
}

// ParsePrivateKey decodes a PEM-encoded PKCS#8, SEC1 EC, or PKCS#1 RSA private
// key.
func ParsePrivateKey(privateKeyPEM []byte) (crypto.PrivateKey, error) {
	block, _ := pem.Decode(privateKeyPEM)
	if block == nil {
		return nil, invalidf("private key is not PEM")
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	return nil, invalidf("unsupported private key encoding")
}

// MatchPrivateKey verifies that privateKey is a crypto.Signer whose public
// half matches the leaf certificate.
func MatchPrivateKey(privateKey crypto.PrivateKey, leaf *x509.Certificate) error {
	signer, ok := privateKey.(crypto.Signer)
	if !ok {
		return invalidf("private key does not implement crypto.Signer")
	}
	keyDER, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return invalidf("marshal private key public half: %v", err)
	}
	certDER, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil {
		return invalidf("marshal certificate public key: %v", err)
	}
	if !bytes.Equal(keyDER, certDER) {
		return invalidf("private key does not match leaf certificate")
	}
	return nil
}

// MatchOptions controls SAN comparison.
type MatchOptions struct {
	// UseCommonName falls back to the subject CN when requested is empty.
	UseCommonName bool
	// NormalizeLeafNames lower-cases and trims trailing dots on the leaf SANs
	// before comparing. The ACME issuer compares raw SANs because it controls
	// the requested names, while the certificate repository normalises stored
	// names.
	NormalizeLeafNames bool
}

// MatchNames verifies that the leaf SANs match the requested names exactly.
func MatchNames(leaf *x509.Certificate, requested []string, opts MatchOptions) error {
	want := append([]string(nil), requested...)
	got := append([]string(nil), leaf.DNSNames...)
	if len(want) == 0 && opts.UseCommonName && leaf.Subject.CommonName != "" {
		want = []string{strings.ToLower(leaf.Subject.CommonName)}
	}
	if opts.NormalizeLeafNames {
		for i := range got {
			got[i] = NormalizeName(got[i])
		}
	}
	sort.Strings(want)
	sort.Strings(got)
	if err := equalStringSets(want, got); err != nil {
		return invalidf("SAN mismatch: requested %v, got %v", want, got)
	}
	return nil
}

// equalStringSets compares two sorted slices element by element. Comparing
// joined strings is not safe: a NUL byte inside a name would let
// {"a\x00b", "c"} and {"a", "b\x00c"} encode identically.
func equalStringSets(a, b []string) error {
	if len(a) != len(b) {
		return errors.New("different number of names")
	}
	for i := range a {
		if a[i] != b[i] {
			return fmt.Errorf("name %d differs: %q != %q", i, a[i], b[i])
		}
	}
	return nil
}

// ValidateLeafProfile verifies that leaf has the profile of a TLS server
// certificate: it must not be a CA, and when KeyUsage or ExtKeyUsage are
// present they must permit serving TLS. CAs occasionally return a CA
// certificate, and the leaf certificate is the one whose private key ends up
// on edge nodes, so this is checked at every boundary that inspects issued
// material.
func ValidateLeafProfile(leaf *x509.Certificate) error {
	if leaf == nil {
		return invalidf("leaf is nil")
	}
	if leaf.IsCA {
		return invalidf("leaf is a CA certificate")
	}
	if leaf.KeyUsage&x509.KeyUsageCertSign != 0 {
		return invalidf("leaf has the certificate-signing key usage")
	}
	if leaf.KeyUsage != 0 && leaf.KeyUsage&(x509.KeyUsageDigitalSignature|x509.KeyUsageKeyEncipherment) == 0 {
		return invalidf("leaf key usage does not allow TLS: %v", leaf.KeyUsage)
	}
	if len(leaf.ExtKeyUsage) > 0 {
		server := false
		for _, eku := range leaf.ExtKeyUsage {
			if eku == x509.ExtKeyUsageServerAuth || eku == x509.ExtKeyUsageAny {
				server = true
				break
			}
		}
		if !server {
			return invalidf("leaf extended key usage does not allow server auth: %v", leaf.ExtKeyUsage)
		}
	}
	return nil
}

// CheckFullchainLeaf verifies that fullchainPEM begins with leaf. A fullchain
// that starts with a different certificate would be served to agents as the
// leaf, so the persistence boundary rejects it instead of storing mixed
// material.
func CheckFullchainLeaf(fullchainPEM []byte, leaf *x509.Certificate) error {
	if leaf == nil {
		return invalidf("leaf is nil")
	}
	certs, err := ParseChain(fullchainPEM)
	if err != nil {
		return err
	}
	if !bytes.Equal(certs[0].Raw, leaf.Raw) {
		return invalidf("fullchain does not start with the leaf certificate")
	}
	return nil
}

// Fingerprint returns the lower-case hex SHA-256 of the DER certificate.
func Fingerprint(leaf *x509.Certificate) string {
	sum := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(sum[:])
}
