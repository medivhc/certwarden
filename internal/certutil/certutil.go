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
	"sort"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

// ErrInvalid marks malformed DNS names or certificate material. Callers can
// use errors.Is to classify a validation failure without matching error text.
var ErrInvalid = errors.New("invalid certificate material")

const (
	// maxDNSNameLength is the longest textual DNS name accepted in a SAN.
	maxDNSNameLength = 253
	// maxDNSLabelLength is the longest single label (RFC 1035).
	maxDNSLabelLength = 63
	// maxDNSNames matches the per-certificate SAN limit used by public ACME
	// CAs and prevents unbounded order payloads.
	maxDNSNames = 100
	// MaxCertificateLifetime bounds the validity window accepted from a CA.
	// Public TLS certificates are short-lived; a multi-decade certificate would
	// silently opt out of renewal and extend key exposure.
	MaxCertificateLifetime = 10 * 365 * 24 * time.Hour
)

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
// names. Wildcards are allowed only as a leading "*." label, and
// internationalised names are converted to their ASCII form.
func NormalizeNames(names []string) ([]string, error) {
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := NormalizeName(raw)
		if name == "" {
			return nil, invalidf("empty domain name")
		}
		if strings.Contains(name, "..") || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
			return nil, invalidf("invalid domain %q", raw)
		}
		if strings.Contains(name, "*") {
			if !strings.HasPrefix(name, "*.") || strings.Count(name, "*") != 1 || strings.TrimPrefix(name, "*.") == "" {
				return nil, invalidf("invalid wildcard %q", raw)
			}
		}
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
	if len(out) > maxDNSNames {
		return nil, invalidf("too many domain names: %d (limit %d)", len(out), maxDNSNames)
	}
	return out, nil
}

// validateDNSName enforces the wire-format limits and hostname alphabet that
// ACME CAs apply. Without this check overlong names, control characters, or
// underscores would reach the CA, logs, and persistent storage before being
// rejected (or accepted by a more permissive private CA).
func validateDNSName(name string) error {
	if len(name) > maxDNSNameLength {
		return fmt.Errorf("name is %d bytes, limit is %d", len(name), maxDNSNameLength)
	}
	host := name
	if strings.HasPrefix(host, "*.") {
		host = host[2:]
	}
	if host == "" {
		return errors.New("empty name")
	}
	for _, label := range strings.Split(host, ".") {
		if err := validateDNSLabel(label); err != nil {
			return err
		}
	}
	return nil
}

func validateDNSLabel(label string) error {
	if len(label) == 0 {
		return errors.New("empty label")
	}
	if len(label) > maxDNSLabelLength {
		return fmt.Errorf("label is %d bytes, limit is %d", len(label), maxDNSLabelLength)
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return fmt.Errorf("label %q starts or ends with a hyphen", label)
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			continue
		}
		return fmt.Errorf("label %q contains invalid character %q", label, c)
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
	if !equalNames(want, got) {
		return invalidf("SAN mismatch: requested %v, got %v", want, got)
	}
	return nil
}

// equalNames compares the sorted SAN lists element-wise. Joining them with a
// separator would let a name containing that byte alias a longer list (for
// example ["a", "b"] versus ["a\x00b"]).
func equalNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Fingerprint returns the lower-case hex SHA-256 of the DER certificate.
func Fingerprint(leaf *x509.Certificate) string {
	sum := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(sum[:])
}
