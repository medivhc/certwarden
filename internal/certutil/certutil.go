// Package certutil contains the DNS-name and X.509 checks shared by the ACME
// issuer and the certificate repository. Keeping them in one place guarantees
// that a certificate accepted at issuance is validated with the same rules when
// it is persisted.
package certutil

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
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

// Boundary limits applied to certificate requests and to material returned by
// a CA. They are generous for real TLS certificates but stop degenerate input
// (thousands of SANs, 60 KB labels, multi-decade validity) from reaching the
// ACME client, the store, or disk.
const (
	// MaxNames is the largest number of DNS SANs accepted for one certificate.
	MaxNames = 100
	// MaxNameLength is the maximum length of a normalized DNS name, excluding
	// the trailing root dot.
	MaxNameLength = 253
	// MaxLabelLength is the maximum length of one DNS label.
	MaxLabelLength = 63
	// MaxChainCertificates bounds the certificates accepted in one PEM chain.
	MaxChainCertificates = 16
	// MaxSerialBytes is the RFC 5280 limit for a certificate serial number.
	MaxSerialBytes = 20
	// MaxCertificateLifetime is the longest validity window accepted from a
	// CA. Public TLS trust programs cap certificates well below this; the limit
	// only rejects wildly out-of-range material from a broken or hostile CA.
	MaxCertificateLifetime = 825 * 24 * time.Hour
	// MaxPEMInputSize bounds each PEM input accepted by the parsers. Real
	// certificate, chain, and key files are a few KiB.
	MaxPEMInputSize = 4 << 20

	// Lower-case aliases retain the internal names used by the parser tests.
	maxDNSNames            = MaxNames
	maxDNSNameLength       = MaxNameLength
	maxDNSLabelLength      = MaxLabelLength
	maxNameLength          = MaxNameLength
	maxLabelLength         = MaxLabelLength
	maxChainCertificates   = MaxChainCertificates
	maxPEMInputSize        = MaxPEMInputSize
	maxCertificateLifetime = MaxCertificateLifetime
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
//
// Boundary rules: no NUL bytes or other control characters, no whitespace or
// path separators, only LDH (letters, digits, hyphen) labels, labels of at most
// 63 bytes, names of at most 253 bytes, at most MaxNames entries, and no IP
// literals (certwarden only issues DNS names).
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
		wildcard := false
		if strings.Contains(name, "*") {
			if !strings.HasPrefix(name, "*.") || strings.Count(name, "*") != 1 || strings.TrimPrefix(name, "*.") == "" {
				return nil, invalidf("invalid wildcard %q", raw)
			}
			wildcard = true
		}
		if !IsASCII(name) {
			ascii, err := idna.ToASCII(name)
			if err != nil {
				return nil, invalidf("invalid domain %q: %v", raw, err)
			}
			name = NormalizeName(ascii)
			// IDNA mapping can rewrite characters and change label lengths, so
			// re-run the structural and wildcard checks on the ASCII form
			// rather than trusting the pre-conversion input. In particular, a
			// full-width asterisk must never become an ASCII wildcard.
			if strings.Contains(name, "*") && !wildcard {
				return nil, invalidf("invalid wildcard %q", raw)
			}
			if wildcard && !strings.HasPrefix(name, "*.") {
				return nil, invalidf("invalid wildcard %q", raw)
			}
		}
		if err := ValidateName(name); err != nil {
			return nil, invalidf("invalid domain %q: %v", raw, err)
		}
		if _, ok := seen[name]; ok {
			continue
		}
		if len(out) >= MaxNames {
			return nil, invalidf("too many domain names (maximum %d)", MaxNames)
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil, invalidf("no domain names requested")
	}
	return out, nil
}

// ValidateName checks an already-normalized DNS name against the certificate
// profile. Callers can use it to revalidate names received over the wire.
func ValidateName(name string) error {
	name = NormalizeName(name)
	if name == "" {
		return invalidf("empty domain name")
	}
	if len(name) > MaxNameLength {
		return invalidf("domain name is longer than %d bytes", MaxNameLength)
	}
	host := name
	if strings.HasPrefix(name, "*.") {
		host = strings.TrimPrefix(name, "*.")
		if host == "" {
			return invalidf("empty wildcard domain")
		}
	}
	if strings.Contains(name, "*") && !strings.HasPrefix(name, "*.") {
		return invalidf("wildcard is only allowed as a leading label")
	}
	if net.ParseIP(host) != nil {
		return invalidf("IP address %q is not a DNS name", host)
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" {
			return invalidf("empty DNS label")
		}
		if len(label) > MaxLabelLength {
			return invalidf("DNS label is longer than %d bytes", MaxLabelLength)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return invalidf("DNS label starts or ends with a hyphen")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' {
				continue
			}
			return invalidf("illegal character %q in DNS name", c)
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

// ParseLeaf decodes exactly one PEM CERTIFICATE block. Data before or after the
// block, additional certificate blocks, and non-certificate blocks are
// rejected so the bytes validated here are the same bytes that get persisted
// as cert.pem. Callers holding a fullchain must split it first.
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
// blocks, non-certificate blocks, and chains longer than MaxChainCertificates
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
	if len(data) > MaxPEMInputSize {
		return nil, fmt.Errorf("PEM input larger than %d bytes", MaxPEMInputSize)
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
		if len(certs) > MaxChainCertificates {
			return nil, fmt.Errorf("more than %d certificates", MaxChainCertificates)
		}
	}
}

// ParsePrivateKey decodes a PEM-encoded PKCS#8, SEC1 EC, or PKCS#1 RSA private
// key. Only a single recognised private-key block is accepted.
func ParsePrivateKey(privateKeyPEM []byte) (crypto.PrivateKey, error) {
	if len(privateKeyPEM) > MaxPEMInputSize {
		return nil, invalidf("private key PEM larger than %d bytes", MaxPEMInputSize)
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
// windows and lifetimes beyond MaxCertificateLifetime are rejected even though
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
	if lifetime := leaf.NotAfter.Sub(leaf.NotBefore); lifetime > MaxCertificateLifetime {
		return invalidf("certificate lifetime %s exceeds maximum %s", lifetime, MaxCertificateLifetime)
	}
	if !leaf.NotAfter.After(now) {
		return invalidf("certificate expired at %s", leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if leaf.NotBefore.After(now.Add(skew)) {
		return invalidf("certificate is not valid before %s", leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	return nil
}

// ValidateLeaf enforces the leaf-certificate profile shared by the ACME issuer,
// the certificate repository, and the agent installer:
//
//   - the certificate is not a CA and does not carry signing usage or a
//     non-serverAuth extended key usage;
//   - the certificate carries only DNS SANs, at most MaxNames, without
//     duplicates, and every name passes ValidateName;
//   - the serial number is positive and at most MaxSerialBytes;
//   - the validity window is ordered, not longer than MaxCertificateLifetime,
//     currently valid, and not too far in the future (clockSkew);
//   - the public key is at least RSA-2048, ECDSA P-256, or Ed25519. A nil key
//     is tolerated because synthetic certificates may omit it; parsed
//     certificates always carry a key.
//
// crypto/x509 happily parses zero serials, inverted windows, and long
// lifetimes, so these checks cannot be delegated to the parser.
func ValidateLeaf(leaf *x509.Certificate, now time.Time, clockSkew time.Duration) error {
	if leaf == nil {
		return invalidf("certificate is nil")
	}
	if leaf.IsCA {
		return invalidf("leaf certificate is a CA certificate")
	}
	if leaf.KeyUsage&x509.KeyUsageCertSign != 0 {
		return invalidf("leaf certificate has keyCertSign usage")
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
		return invalidf("leaf certificate contains non-DNS SANs")
	}
	if len(leaf.DNSNames) > MaxNames {
		return invalidf("certificate contains more than %d SANs", MaxNames)
	}
	seen := make(map[string]struct{}, len(leaf.DNSNames))
	for _, raw := range leaf.DNSNames {
		name := NormalizeName(raw)
		if err := ValidateName(name); err != nil {
			return invalidf("invalid certificate SAN %q: %v", raw, err)
		}
		if _, ok := seen[name]; ok {
			return invalidf("certificate contains duplicate SAN %q", raw)
		}
		seen[name] = struct{}{}
	}
	if leaf.SerialNumber == nil || leaf.SerialNumber.Sign() <= 0 {
		return invalidf("certificate serial number is not positive")
	}
	if leaf.SerialNumber.BitLen() > MaxSerialBytes*8 {
		return invalidf("certificate serial number is longer than %d bytes", MaxSerialBytes)
	}
	if err := ValidateValidity(leaf, now, clockSkew); err != nil {
		return err
	}
	switch public := leaf.PublicKey.(type) {
	case nil:
		// Synthetic certificates in tests may omit the key; parsed
		// certificates always carry one.
	case *rsa.PublicKey:
		if public == nil || public.N == nil || public.N.BitLen() < 2048 {
			return invalidf("RSA public key is smaller than 2048 bits")
		}
	case *ecdsa.PublicKey:
		if public == nil || public.Curve == nil || public.Curve.Params().BitSize < 256 {
			return invalidf("ECDSA public key is smaller than P-256")
		}
	case ed25519.PublicKey:
		if len(public) != ed25519.PublicKeySize {
			return invalidf("invalid Ed25519 public key")
		}
	default:
		return invalidf("unsupported public key type %T", leaf.PublicKey)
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
// Leaf certificates carrying IP, email, or URI SANs are rejected outright:
// certwarden only requests DNS names, so any other identity is unexpected.
func MatchNames(leaf *x509.Certificate, requested []string, opts MatchOptions) error {
	if len(leaf.IPAddresses) > 0 || len(leaf.EmailAddresses) > 0 || len(leaf.URIs) > 0 {
		return invalidf("leaf certificate carries SANs other than DNS names")
	}
	want := append([]string(nil), requested...)
	got := append([]string(nil), leaf.DNSNames...)
	if len(want) == 0 && opts.UseCommonName && leaf.Subject.CommonName != "" {
		want = []string{NormalizeName(leaf.Subject.CommonName)}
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

// equalNames compares two sorted name lists element by element. A joined-string
// comparison would let a NUL byte inside a name alias two different SAN sets.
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
