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
	"time"

	"golang.org/x/net/idna"
)

const (
	// maxNameLength is the DNS presentation-format limit (RFC 1035/5280).
	maxNameLength = 253
	// maxLabelLength is the per-label limit (RFC 1035).
	maxLabelLength = 63
	// maxChainCertificates bounds the number of certificates accepted in one
	// PEM chain. Real-world chains rarely exceed four certificates.
	maxChainCertificates = 10
	// maxPEMInputSize bounds any single PEM input before parsing. Leaf, chain,
	// and key files are a few KiB; anything near this is abusive.
	maxPEMInputSize = 4 << 20
	// maxCertificateLifetime bounds the validity window accepted for a leaf.
	// Public TLS certificates are far shorter; the cap only rejects wildly
	// out-of-range material from a broken or hostile CA.
	maxCertificateLifetime = 825 * 24 * time.Hour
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
		if !IsASCII(name) {
			ascii, err := idna.ToASCII(name)
			if err != nil {
				return nil, invalidf("invalid domain %q: %v", raw, err)
			}
			name = NormalizeName(ascii)
			if name == "" {
				return nil, invalidf("empty domain name")
			}
		}
		// Validate after IDNA conversion: a Unicode input can map to an ASCII
		// name with empty or over-long labels that the raw bytes would hide.
		if err := validateNameSyntax(name); err != nil {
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

// validateNameSyntax enforces the LDH (letters, digits, hyphen) rules that a
// dNSName SAN must satisfy, plus wildcard placement. name is already lower-cased
// and has no trailing dot.
func validateNameSyntax(name string) error {
	if len(name) > maxNameLength {
		return fmt.Errorf("name exceeds %d characters", maxNameLength)
	}
	host := name
	if strings.HasPrefix(host, "*.") {
		host = host[len("*."):]
		// A wildcard over a bare TLD (*.com) would match every second-level
		// name under that TLD; no ACME CA should issue it.
		if !strings.Contains(host, ".") {
			return errors.New("wildcard must cover at least two labels")
		}
	} else if strings.Contains(host, "*") {
		return errors.New("wildcard is only allowed as a leading label")
	}
	if host == "" || strings.Contains(host, "*") {
		return errors.New("wildcard is only allowed as a leading label")
	}
	// An IP literal belongs in the IPAddresses SAN; treating it as a DNS name
	// silently issues a certificate that no TLS client will match.
	if net.ParseIP(name) != nil || net.ParseIP(host) != nil {
		return errors.New("IP address must be requested as an IP SAN, not a DNS name")
	}
	for _, label := range strings.Split(host, ".") {
		if err := validateLabel(label); err != nil {
			return err
		}
	}
	return nil
}

func validateLabel(label string) error {
	if label == "" {
		return errors.New("empty label")
	}
	if len(label) > maxLabelLength {
		return fmt.Errorf("label %q exceeds %d characters", label, maxLabelLength)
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

// ParseLeaf decodes exactly one PEM certificate block and parses it as an
// X.509 certificate. Data before or after the block, additional blocks, and
// non-certificate blocks are rejected so the bytes validated here are the same
// bytes that get persisted as cert.pem.
func ParseLeaf(certPEM []byte) (*x509.Certificate, error) {
	if len(certPEM) == 0 {
		return nil, invalidf("leaf PEM is empty")
	}
	certs, err := decodeCertificatesPEM(certPEM)
	if err != nil {
		return nil, invalidf("parse leaf: %v", err)
	}
	if len(certs) != 1 {
		return nil, invalidf("leaf must contain exactly one certificate, got %d", len(certs))
	}
	return certs[0], nil
}

// ParseChain decodes every CERTIFICATE block in chainPEM. Data outside PEM
// blocks, non-certificate blocks, and chains longer than maxChainCertificates
// are rejected.
func ParseChain(chainPEM []byte) ([]*x509.Certificate, error) {
	certs, err := decodeCertificatesPEM(chainPEM)
	if err != nil {
		return nil, invalidf("parse chain: %v", err)
	}
	if len(certs) == 0 {
		return nil, invalidf("chain contains no certificates")
	}
	return certs, nil
}

// decodeCertificatesPEM walks a PEM document strictly: every byte outside a
// block must be whitespace, every block must be a CERTIFICATE, and the block
// count is bounded.
func decodeCertificatesPEM(data []byte) ([]*x509.Certificate, error) {
	if len(data) > maxPEMInputSize {
		return nil, fmt.Errorf("PEM input larger than %d bytes", maxPEMInputSize)
	}
	var certs []*x509.Certificate
	rest := data
	for {
		trimmed := bytes.TrimLeft(rest, " \t\r\n")
		if len(trimmed) == 0 {
			return certs, nil
		}
		if !bytes.HasPrefix(trimmed, []byte("-----BEGIN ")) {
			return nil, errors.New("unexpected data outside a PEM block")
		}
		block, remaining := pem.Decode(trimmed)
		if block == nil {
			return nil, errors.New("malformed PEM block")
		}
		rest = remaining
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("unexpected PEM block %q", block.Type)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		certs = append(certs, cert)
		if len(certs) > maxChainCertificates {
			return nil, fmt.Errorf("more than %d certificates", maxChainCertificates)
		}
	}
}

// ParsePrivateKey decodes a PEM-encoded PKCS#8, SEC1 EC, or PKCS#1 RSA private
// key. Only a single recognised private-key block is accepted.
func ParsePrivateKey(privateKeyPEM []byte) (crypto.PrivateKey, error) {
	if len(privateKeyPEM) > maxPEMInputSize {
		return nil, invalidf("private key PEM larger than %d bytes", maxPEMInputSize)
	}
	trimmed := bytes.TrimLeft(privateKeyPEM, " \t\r\n")
	if len(trimmed) == 0 || !bytes.HasPrefix(trimmed, []byte("-----BEGIN ")) {
		return nil, invalidf("private key is not PEM")
	}
	block, rest := pem.Decode(trimmed)
	if block == nil {
		return nil, invalidf("private key is not PEM")
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, invalidf("private key PEM contains trailing data")
	}
	switch block.Type {
	case "PRIVATE KEY", "EC PRIVATE KEY", "RSA PRIVATE KEY":
	default:
		return nil, invalidf("unsupported private key PEM block %q", block.Type)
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

// ValidateLeafProfile rejects certificate profiles that must never be stored
// or served as a TLS end-entity certificate: CA certificates, signing-capable
// keys, missing digitalSignature usage, non-serverAuth EKU, and non-DNS SANs.
// The checks are deliberately independent of chain verification so they also
// apply when the issuer returns no chain.
func ValidateLeafProfile(leaf *x509.Certificate) error {
	if leaf == nil {
		return invalidf("certificate is nil")
	}
	if leaf.IsCA {
		return invalidf("certificate is a CA certificate, not an end-entity leaf")
	}
	if leaf.KeyUsage&x509.KeyUsageCertSign != 0 {
		return invalidf("leaf certificate has keyCertSign usage")
	}
	if leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return invalidf("leaf certificate lacks digitalSignature key usage")
	}
	if len(leaf.UnknownExtKeyUsage) > 0 {
		return invalidf("leaf certificate has unknown extended key usage")
	}
	if len(leaf.ExtKeyUsage) > 0 {
		serverAuth := false
		for _, usage := range leaf.ExtKeyUsage {
			if usage == x509.ExtKeyUsageServerAuth || usage == x509.ExtKeyUsageAny {
				serverAuth = true
			}
		}
		if !serverAuth {
			return invalidf("leaf certificate lacks serverAuth extended key usage")
		}
	}
	if len(leaf.IPAddresses) > 0 || len(leaf.EmailAddresses) > 0 || len(leaf.URIs) > 0 {
		return invalidf("leaf certificate contains SANs other than DNS names")
	}
	return nil
}

// ValidateValidity checks that a leaf has a sane validity window and is usable
// at now. A small positive skew tolerates clock drift for NotBefore, but
// expired certificates are rejected immediately. Inverted or zero-length
// windows and lifetimes beyond maxCertificateLifetime are rejected even though
// crypto/x509 parses them without complaint.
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
	if lifetime := leaf.NotAfter.Sub(leaf.NotBefore); lifetime > maxCertificateLifetime {
		return invalidf("certificate lifetime %s exceeds maximum %s", lifetime, maxCertificateLifetime)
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
	if len(chain) > maxChainCertificates {
		return invalidf("chain contains more than %d certificates", maxChainCertificates)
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
	// Compare element-wise instead of joining with a separator: a NUL byte
	// inside a SAN must not let two different name sets collide.
	if !slices.Equal(want, got) {
		return invalidf("SAN mismatch: requested %v, got %v", want, got)
	}
	return nil
}

// Fingerprint returns the lower-case hex SHA-256 of the DER certificate.
func Fingerprint(leaf *x509.Certificate) string {
	sum := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(sum[:])
}
