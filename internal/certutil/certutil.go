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
	"time"

	"golang.org/x/net/idna"
)

// ErrInvalid marks malformed DNS names or certificate material. Callers can
// use errors.Is to classify a validation failure without matching error text.
var ErrInvalid = errors.New("invalid certificate material")

const (
	// MaxChainCertificates bounds the number of certificates accepted in one
	// PEM chain, so a hostile response cannot force unbounded parsing.
	MaxChainCertificates = 32

	// MaxPEMInputSize bounds each PEM input accepted by the parsers. Real
	// leaf, chain, and key files are a few KiB.
	MaxPEMInputSize = 4 << 20

	// maxDNSNameLength is the maximum presentation-form length of a domain
	// name, excluding the trailing root dot (RFC 1035).
	maxDNSNameLength = 253

	// maxDNSLabelLength is the maximum length of one DNS label (RFC 1035).
	maxDNSLabelLength = 63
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
			return nil, err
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

// validateDNSName enforces the DNS presentation rules used by the issuer and
// the repository: at most 253 bytes, labels of 1-63 bytes, and only letters,
// digits, and interior hyphens. IP literals are rejected because this workflow
// only orders DNS names, and wildcards must cover a name with at least two
// labels (not a bare TLD).
func validateDNSName(name string) error {
	if len(name) > maxDNSNameLength {
		return invalidf("domain is longer than %d bytes", maxDNSNameLength)
	}
	if net.ParseIP(name) != nil {
		return invalidf("domain %q is an IP address, not a DNS name", name)
	}
	labels := strings.Split(name, ".")
	if labels[0] == "*" {
		if len(labels) < 3 {
			return invalidf("wildcard %q must cover at least two labels", name)
		}
		labels = labels[1:]
	}
	for _, label := range labels {
		if len(label) == 0 {
			return invalidf("domain %q contains an empty label", name)
		}
		if len(label) > maxDNSLabelLength {
			return invalidf("domain %q contains a label longer than %d bytes", name, maxDNSLabelLength)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return invalidf("domain %q contains a label that starts or ends with a hyphen", name)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' {
				continue
			}
			return invalidf("domain %q contains an illegal character %q", name, c)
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
	if len(certPEM) == 0 {
		return nil, invalidf("leaf PEM is empty")
	}
	if len(certPEM) > MaxPEMInputSize {
		return nil, invalidf("leaf PEM is larger than %d bytes", MaxPEMInputSize)
	}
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
// block types. Inputs larger than MaxPEMInputSize, chains with more than
// MaxChainCertificates, and trailing non-PEM data are rejected.
func ParseChain(chainPEM []byte) ([]*x509.Certificate, error) {
	if len(chainPEM) > MaxPEMInputSize {
		return nil, invalidf("chain PEM is larger than %d bytes", MaxPEMInputSize)
	}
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
		if len(certs) > MaxChainCertificates {
			return nil, invalidf("chain contains more than %d certificates", MaxChainCertificates)
		}
	}
	if len(certs) == 0 {
		return nil, invalidf("chain contains no certificates")
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return nil, invalidf("chain contains trailing non-PEM data")
	}
	return certs, nil
}

// ParsePrivateKey decodes a PEM-encoded PKCS#8, SEC1 EC, or PKCS#1 RSA private
// key.
func ParsePrivateKey(privateKeyPEM []byte) (crypto.PrivateKey, error) {
	if len(privateKeyPEM) == 0 {
		return nil, invalidf("private key PEM is empty")
	}
	if len(privateKeyPEM) > MaxPEMInputSize {
		return nil, invalidf("private key PEM is larger than %d bytes", MaxPEMInputSize)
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

// ValidateLeafProfile rejects material that parses as a certificate but is not
// a usable end-entity TLS leaf: CA certificates, leaves that carry non-DNS SAN
// types, and leaves whose KeyUsage/ExtKeyUsage excludes TLS server use.
func ValidateLeafProfile(leaf *x509.Certificate) error {
	if leaf == nil {
		return invalidf("certificate is nil")
	}
	if leaf.IsCA {
		return invalidf("certificate is a CA certificate, not an end-entity leaf")
	}
	if leaf.KeyUsage != 0 {
		if leaf.KeyUsage&x509.KeyUsageCertSign != 0 {
			return invalidf("leaf certificate has the certificate-signing key usage")
		}
		if leaf.KeyUsage&(x509.KeyUsageDigitalSignature|x509.KeyUsageKeyEncipherment) == 0 {
			return invalidf("leaf certificate key usage does not permit TLS server use")
		}
	}
	if len(leaf.IPAddresses) > 0 || len(leaf.EmailAddresses) > 0 || len(leaf.URIs) > 0 {
		return invalidf("leaf certificate contains SAN entries other than DNS names")
	}
	if len(leaf.ExtKeyUsage) > 0 {
		serverAuth := false
		for _, usage := range leaf.ExtKeyUsage {
			if usage == x509.ExtKeyUsageServerAuth || usage == x509.ExtKeyUsageAny {
				serverAuth = true
				break
			}
		}
		if !serverAuth {
			return invalidf("leaf certificate is not valid for TLS server authentication")
		}
	}
	return nil
}

// ValidateValidity checks that a leaf certificate has a sane validity window
// and is usable at now. A positive skew tolerates clock drift for NotBefore,
// but expired certificates are rejected immediately. Inverted or zero-length
// windows are rejected even though crypto/x509 parses them without complaint.
func ValidateValidity(leaf *x509.Certificate, now time.Time, skew time.Duration) error {
	if leaf == nil {
		return invalidf("certificate is nil")
	}
	if leaf.NotBefore.IsZero() || leaf.NotAfter.IsZero() {
		return invalidf("certificate has no validity window")
	}
	if !leaf.NotBefore.Before(leaf.NotAfter) {
		return invalidf("certificate validity window is inverted: not before %s, not after %s",
			leaf.NotBefore.UTC().Format(time.RFC3339), leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if !leaf.NotAfter.After(now) {
		return invalidf("certificate expired at %s", leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if leaf.NotBefore.After(now.Add(skew)) {
		return invalidf("certificate is not valid before %s", leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	return nil
}

// ValidateChain checks that chain is an ordered issuer path for leaf. An empty
// chain is accepted only when leaf is self-signed, which keeps explicitly
// self-signed private certificates working without allowing a caller to drop
// the issuer chain of a CA-signed leaf. Each issuer must be a CA allowed to
// sign certificates and must satisfy its own path-length constraint.
func ValidateChain(leaf *x509.Certificate, chain []*x509.Certificate) error {
	if leaf == nil {
		return invalidf("certificate is nil")
	}
	if len(chain) > MaxChainCertificates {
		return invalidf("chain contains more than %d certificates", MaxChainCertificates)
	}
	if err := validateSignatureAlgorithm(leaf); err != nil {
		return err
	}
	if len(chain) == 0 {
		if err := leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature); err != nil {
			return invalidf("empty chain requires a self-signed leaf: %v", err)
		}
		return nil
	}

	seen := make(map[string]struct{}, len(chain)+1)
	seen[string(leaf.Raw)] = struct{}{}
	parent := leaf
	for i, cert := range chain {
		if cert == nil {
			return invalidf("chain certificate %d is nil", i)
		}
		if _, ok := seen[string(cert.Raw)]; ok {
			return invalidf("chain contains a duplicate certificate at position %d", i)
		}
		seen[string(cert.Raw)] = struct{}{}
		if err := validateSignatureAlgorithm(cert); err != nil {
			return err
		}
		if err := parent.CheckSignatureFrom(cert); err != nil {
			return invalidf("chain certificate %d does not sign its child: %v", i, err)
		}
		if cert.BasicConstraintsValid && (cert.MaxPathLen > 0 || cert.MaxPathLenZero) && i > cert.MaxPathLen {
			return invalidf("chain certificate %d exceeds its path length constraint of %d", i, cert.MaxPathLen)
		}
		parent = cert
	}
	return nil
}

// validateSignatureAlgorithm rejects algorithms that are broken regardless of
// the runtime's GODEBUG x509sha1 setting. crypto/x509 already refuses these by
// default, but an operator enabling x509sha1=1 must not silently weaken the
// issuance boundary.
func validateSignatureAlgorithm(cert *x509.Certificate) error {
	switch cert.SignatureAlgorithm {
	case x509.MD2WithRSA, x509.MD5WithRSA, x509.SHA1WithRSA, x509.DSAWithSHA1, x509.ECDSAWithSHA1:
		return invalidf("certificate uses insecure signature algorithm %s", cert.SignatureAlgorithm)
	case x509.UnknownSignatureAlgorithm:
		return invalidf("certificate has an unknown signature algorithm")
	default:
		return nil
	}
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
	if strings.Join(want, "\x00") != strings.Join(got, "\x00") {
		return invalidf("SAN mismatch: requested %v, got %v", want, got)
	}
	return nil
}

// Fingerprint returns the lower-case hex SHA-256 of the DER certificate.
func Fingerprint(leaf *x509.Certificate) string {
	sum := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(sum[:])
}
