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
	"slices"
	"sort"
	"strings"

	"golang.org/x/net/idna"
)

const (
	// maxDNSNameLength is the maximum presentation length of a DNS name,
	// excluding the optional trailing root dot (RFC 1035).
	maxDNSNameLength = 253
	// maxDNSLabelLength is the maximum length of a single DNS label.
	maxDNSLabelLength = 63

	// MaxPEMInputSize bounds every PEM blob accepted by the parsers. Real
	// certificates, chains, and keys are a few KiB; a multi-megabyte blob is
	// either a mistake or an attempt to exhaust memory.
	MaxPEMInputSize = 4 << 20
	// MaxChainCertificates bounds how many certificates a chain may contain.
	MaxChainCertificates = 32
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
		// Reject obvious structural damage before IDNA conversion so the
		// converter never sees a name with empty labels.
		if strings.Contains(name, "..") || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
			return nil, invalidf("invalid domain %q", raw)
		}
		if !IsASCII(name) {
			ascii, err := idna.ToASCII(name)
			if err != nil {
				return nil, invalidf("invalid domain %q: %v", raw, err)
			}
			name = NormalizeName(ascii)
			// IDNA mapping can rewrite characters and change label lengths,
			// so re-run the structural and wildcard checks on the ASCII form
			// rather than trusting the pre-conversion input.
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

// validateDNSName enforces the DNS presentation rules the ACME issuer and the
// repository rely on for certificate DNS SANs: at most 253 bytes, labels of
// 1-63 bytes, only lower-case letters, digits, and interior hyphens, and a
// wildcard only as the entire left-most label. Names must already be
// canonicalised (lower-case, no trailing dot) and ASCII.
func validateDNSName(name string) error {
	if len(name) > maxDNSNameLength {
		return invalidf("name longer than %d bytes", maxDNSNameLength)
	}
	// An IP literal is not a DNS name. Accepting one here would later produce
	// a DNS SAN that no client matches, and it invites confusion with the
	// certificate's IP SANs.
	if net.ParseIP(name) != nil {
		return invalidf("IP address is not a DNS name")
	}
	labels := strings.Split(name, ".")
	for i, label := range labels {
		if label == "" {
			return invalidf("empty label")
		}
		if label == "*" {
			// "*.com" is syntactically a wildcard although public CAs will
			// refuse it; "*" alone and "*." are not.
			if i != 0 || len(labels) < 2 {
				return invalidf("misplaced wildcard")
			}
			continue
		}
		if strings.Contains(label, "*") {
			return invalidf("wildcard is only allowed as the left-most label")
		}
		if len(label) > maxDNSLabelLength {
			return invalidf("label longer than %d bytes", maxDNSLabelLength)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return invalidf("label starts or ends with a hyphen")
		}
		for j := 0; j < len(label); j++ {
			c := label[j]
			if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' {
				continue
			}
			return invalidf("illegal character %q", c)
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
// Additional complete CERTIFICATE blocks are allowed (callers routinely pass a
// fullchain), but truncated or non-certificate trailing data is rejected: a
// silently dropped fragment would otherwise be persisted and served as if it
// had been validated.
func ParseLeaf(certPEM []byte) (*x509.Certificate, error) {
	if len(certPEM) == 0 || len(certPEM) > MaxPEMInputSize {
		return nil, invalidf("leaf PEM is empty or larger than %d bytes", MaxPEMInputSize)
	}
	block, rest := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, invalidf("leaf is not a PEM certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, invalidf("parse leaf: %v", err)
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		if _, err := ParseChain(rest); err != nil {
			return nil, invalidf("leaf has trailing data that is not a certificate chain: %v", err)
		}
	}
	return leaf, nil
}

// ParseChain decodes every CERTIFICATE block in chainPEM, ignoring other PEM
// block types. Trailing non-PEM bytes and unbounded chains are rejected so a
// truncated or hostile response cannot be accepted or make the server allocate
// without limit.
func ParseChain(chainPEM []byte) ([]*x509.Certificate, error) {
	if len(chainPEM) > MaxPEMInputSize {
		return nil, invalidf("chain PEM is larger than %d bytes", MaxPEMInputSize)
	}
	var certs []*x509.Certificate
	rest := chainPEM
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			if len(bytes.TrimSpace(rest)) != 0 {
				return nil, invalidf("chain contains trailing non-PEM data")
			}
			break
		}
		rest = remaining
		if block.Type != "CERTIFICATE" {
			continue
		}
		if len(certs) >= MaxChainCertificates {
			return nil, invalidf("chain contains more than %d certificates", MaxChainCertificates)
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
	if len(privateKeyPEM) == 0 || len(privateKeyPEM) > MaxPEMInputSize {
		return nil, invalidf("private key PEM is empty or larger than %d bytes", MaxPEMInputSize)
	}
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

// ValidateLeaf applies the structural checks shared by the ACME issuer and the
// certificate repository. It rejects material this service never requests: a CA
// certificate in the leaf slot, an empty validity window, or extended key usage
// that cannot serve TLS.
func ValidateLeaf(leaf *x509.Certificate) error {
	if leaf == nil {
		return invalidf("leaf certificate is nil")
	}
	if leaf.IsCA || leaf.KeyUsage&x509.KeyUsageCertSign != 0 {
		return invalidf("leaf certificate is a CA certificate")
	}
	if !leaf.NotAfter.After(leaf.NotBefore) {
		return invalidf("certificate validity window is empty (%s .. %s)", leaf.NotBefore.UTC(), leaf.NotAfter.UTC())
	}
	if len(leaf.ExtKeyUsage) > 0 {
		// An absent EKU means "any usage"; a present one must include server
		// auth, otherwise the certificate cannot be deployed for TLS.
		if !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) &&
			!slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageAny) {
			return invalidf("certificate extended key usage does not allow server authentication")
		}
	}
	return nil
}

// MatchNames verifies that the leaf SANs match the requested names exactly.
// Only DNS SANs are considered: any IP, email, or URI SAN is unrequested and
// rejected, as is a DNS SAN duplicated in the certificate. The comparison is
// element-wise after sorting rather than a joined string, so names containing a
// separator byte cannot collide with a different set of names.
func MatchNames(leaf *x509.Certificate, requested []string, opts MatchOptions) error {
	if leaf == nil {
		return invalidf("leaf certificate is nil")
	}
	if len(leaf.IPAddresses) > 0 || len(leaf.EmailAddresses) > 0 || len(leaf.URIs) > 0 {
		return invalidf("certificate contains unrequested SAN types (IP=%d, email=%d, URI=%d)",
			len(leaf.IPAddresses), len(leaf.EmailAddresses), len(leaf.URIs))
	}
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
	seen := make(map[string]struct{}, len(got))
	for _, name := range got {
		if _, ok := seen[name]; ok {
			return invalidf("certificate contains duplicate SAN %q", name)
		}
		seen[name] = struct{}{}
	}
	sort.Strings(want)
	sort.Strings(got)
	if len(want) != len(got) {
		return invalidf("SAN mismatch: requested %v, got %v", want, got)
	}
	for i := range want {
		if want[i] != got[i] {
			return invalidf("SAN mismatch: requested %v, got %v", want, got)
		}
	}
	return nil
}

// Fingerprint returns the lower-case hex SHA-256 of the DER certificate.
func Fingerprint(leaf *x509.Certificate) string {
	sum := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(sum[:])
}
