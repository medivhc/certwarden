package acme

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

const nameValidationSkew = 5 * time.Minute

func normalizeNames(names []string) ([]string, error) {
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
		if name == "" {
			return nil, fmt.Errorf("%w: empty domain name", ErrCertificateInvalid)
		}
		if strings.Contains(name, "..") || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
			return nil, fmt.Errorf("%w: invalid domain %q", ErrCertificateInvalid, raw)
		}
		if strings.Contains(name, "*") {
			if !strings.HasPrefix(name, "*.") || strings.Count(name, "*") != 1 {
				return nil, fmt.Errorf("%w: invalid wildcard %q", ErrCertificateInvalid, raw)
			}
			if strings.TrimPrefix(name, "*.") == "" {
				return nil, fmt.Errorf("%w: invalid wildcard %q", ErrCertificateInvalid, raw)
			}
		}
		if !isASCII(name) {
			ascii, err := idna.ToASCII(name)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid domain %q: %v", ErrCertificateInvalid, raw, err)
			}
			name = strings.ToLower(ascii)
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no domain names requested", ErrCertificateInvalid)
	}
	return out, nil
}

type issuedValidation struct {
	leaf      *x509.Certificate
	chainPEM  []byte
	fullchain []byte
}

func validateIssued(certPEM, chainPEM, privateKeyPEM []byte, requested []string, roots *x509.CertPool, now time.Time) (*issuedValidation, error) {
	leaf, err := parseLeaf(certPEM)
	if err != nil {
		return nil, err
	}
	privateKey, err := parsePrivateKey(privateKeyPEM)
	if err != nil {
		return nil, err
	}
	if err := matchPrivateKey(privateKey, leaf); err != nil {
		return nil, err
	}
	if err := matchNames(leaf, requested); err != nil {
		return nil, err
	}
	if !leaf.NotAfter.After(now) {
		return nil, fmt.Errorf("%w: certificate already expired at %s", ErrCertificateInvalid, leaf.NotAfter.UTC())
	}
	if leaf.NotBefore.After(now.Add(nameValidationSkew)) {
		return nil, fmt.Errorf("%w: certificate not valid before %s", ErrCertificateInvalid, leaf.NotBefore.UTC())
	}
	if len(chainPEM) > 0 {
		if err := verifyChain(leaf, chainPEM, roots, now); err != nil {
			return nil, err
		}
	}
	fullchain := append(append([]byte(nil), certPEM...), chainPEM...)
	return &issuedValidation{leaf: leaf, chainPEM: chainPEM, fullchain: fullchain}, nil
}

// ErrCertificateInvalid is returned when an issued certificate fails local
// validation before it is stored or distributed.
var ErrCertificateInvalid = errors.New("acme: certificate invalid")

func parseLeaf(certPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("%w: leaf is not PEM certificate", ErrCertificateInvalid)
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: parse leaf: %v", ErrCertificateInvalid, err)
	}
	return leaf, nil
}

func parsePrivateKey(privateKeyPEM []byte) (crypto.PrivateKey, error) {
	block, _ := pem.Decode(privateKeyPEM)
	if block == nil {
		return nil, fmt.Errorf("%w: private key is not PEM", ErrCertificateInvalid)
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
	return nil, fmt.Errorf("%w: unsupported private key encoding", ErrCertificateInvalid)
}

func matchPrivateKey(privateKey crypto.PrivateKey, leaf *x509.Certificate) error {
	signer, ok := privateKey.(crypto.Signer)
	if !ok {
		return fmt.Errorf("%w: private key does not implement crypto.Signer", ErrCertificateInvalid)
	}
	keyDER, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return fmt.Errorf("%w: marshal private key public half: %v", ErrCertificateInvalid, err)
	}
	certDER, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil {
		return fmt.Errorf("%w: marshal certificate public key: %v", ErrCertificateInvalid, err)
	}
	if !bytes.Equal(keyDER, certDER) {
		return fmt.Errorf("%w: private key does not match leaf certificate", ErrCertificateInvalid)
	}
	return nil
}

func matchNames(leaf *x509.Certificate, requested []string) error {
	want := append([]string(nil), requested...)
	got := append([]string(nil), leaf.DNSNames...)
	if len(want) == 0 && leaf.Subject.CommonName != "" {
		want = []string{strings.ToLower(leaf.Subject.CommonName)}
	}
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(want, "\x00") != strings.Join(got, "\x00") {
		return fmt.Errorf("%w: SAN mismatch: requested %v, got %v", ErrCertificateInvalid, want, got)
	}
	return nil
}

func verifyChain(leaf *x509.Certificate, chainPEM []byte, roots *x509.CertPool, now time.Time) error {
	intermediates := x509.NewCertPool()
	rest := chainPEM
	found := false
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
			return fmt.Errorf("%w: parse chain: %v", ErrCertificateInvalid, err)
		}
		intermediates.AddCert(cert)
		found = true
	}
	if !found {
		return fmt.Errorf("%w: chain contains no certificates", ErrCertificateInvalid)
	}
	_, err := leaf.Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return fmt.Errorf("%w: verify chain: %v", ErrCertificateInvalid, err)
	}
	return nil
}

func certificateFingerprint(leaf *x509.Certificate) string {
	sum := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(sum[:])
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
