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
	"slices"
	"sort"
	"strings"
	"time"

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
		if len(out) >= MaxNames {
			return nil, invalidf("too many domain names (maximum %d)", MaxNames)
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
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, invalidf("leaf PEM contains trailing data")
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
		if len(certs) > MaxChainCertificates {
			return nil, invalidf("chain contains more than %d certificates", MaxChainCertificates)
		}
	}
	if len(certs) == 0 {
		return nil, invalidf("chain contains no certificates")
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, invalidf("chain contains trailing non-PEM data")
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
	if len(privateKeyPEM) == 0 || len(privateKeyPEM) > MaxPEMInputSize {
		return nil, invalidf("private key PEM is empty or larger than %d bytes", MaxPEMInputSize)
	}
	block, _ := pem.Decode(privateKeyPEM)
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
// expired certificates are rejected immediately. Inverted windows
// (NotBefore >= NotAfter) and lifetimes beyond maxCertificateLifetime are
// rejected even though crypto/x509 parses them without complaint.
func ValidateValidity(leaf *x509.Certificate, now time.Time, skew time.Duration) error {
	if leaf == nil {
		return invalidf("certificate is nil")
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
		return invalidf("certificate not valid before %s", leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	return nil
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

// ValidateLeaf enforces the leaf-certificate profile shared by the ACME issuer,
// the certificate repository, and the agent installer:
//
//   - the certificate is not a CA and carries only DNS SANs;
//   - SANs are valid DNS names, at most MaxNames, without duplicates;
//   - the serial number is positive and at most MaxSerialBytes;
//   - the validity window is ordered, not longer than MaxCertificateLifetime,
//     currently valid, and not too far in the future (clockSkew);
//   - the public key is at least RSA-2048, ECDSA P-256, or Ed25519.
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
	if leaf.NotBefore.After(now.Add(clockSkew)) {
		return invalidf("certificate not valid before %s", leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	switch public := leaf.PublicKey.(type) {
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
