package acme

import (
	"crypto"
	"crypto/x509"
	"errors"
	"fmt"
	"time"

	"github.com/medivhc/certwarden/internal/certutil"
)

const nameValidationSkew = 5 * time.Minute

// ErrCertificateInvalid is returned when an issued certificate fails local
// validation before it is stored or distributed.
var ErrCertificateInvalid = errors.New("acme: certificate invalid")

// invalidCert classifies a shared certutil validation failure as an ACME
// certificate validation error while preserving the original message.
func invalidCert(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrCertificateInvalid, err)
}

func normalizeNames(names []string) ([]string, error) {
	out, err := certutil.NormalizeNames(names)
	if err != nil {
		return nil, invalidCert(err)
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
	if err := certutil.ValidateLeafProfile(leaf); err != nil {
		return nil, invalidCert(err)
	}
	if err := certutil.ValidateValidity(leaf, now, nameValidationSkew); err != nil {
		return nil, invalidCert(err)
	}
	// An empty chain is only acceptable for an explicitly self-signed leaf
	// (private CA mode). A CA-signed leaf must never be accepted without its
	// issuer chain, which would skip signature and trust-anchor verification.
	if len(chainPEM) == 0 {
		if err := certutil.ValidateChain(leaf, nil); err != nil {
			return nil, invalidCert(err)
		}
	} else if err := verifyChain(leaf, chainPEM, roots, now); err != nil {
		return nil, err
	}
	fullchain := append(append([]byte(nil), certPEM...), chainPEM...)
	return &issuedValidation{leaf: leaf, chainPEM: chainPEM, fullchain: fullchain}, nil
}

func parseLeaf(certPEM []byte) (*x509.Certificate, error) {
	leaf, err := certutil.ParseLeaf(certPEM)
	if err != nil {
		return nil, invalidCert(err)
	}
	return leaf, nil
}

func parsePrivateKey(privateKeyPEM []byte) (crypto.PrivateKey, error) {
	key, err := certutil.ParsePrivateKey(privateKeyPEM)
	if err != nil {
		return nil, invalidCert(err)
	}
	return key, nil
}

func matchPrivateKey(privateKey crypto.PrivateKey, leaf *x509.Certificate) error {
	return invalidCert(certutil.MatchPrivateKey(privateKey, leaf))
}

func matchNames(leaf *x509.Certificate, requested []string) error {
	return invalidCert(certutil.MatchNames(leaf, requested, certutil.MatchOptions{UseCommonName: true}))
}

func verifyChain(leaf *x509.Certificate, chainPEM []byte, roots *x509.CertPool, now time.Time) error {
	certs, err := certutil.ParseChain(chainPEM)
	if err != nil {
		return invalidCert(err)
	}
	if err := certutil.ValidateChain(leaf, certs); err != nil {
		return invalidCert(err)
	}
	intermediates := x509.NewCertPool()
	for _, cert := range certs {
		intermediates.AddCert(cert)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return fmt.Errorf("%w: verify chain: %v", ErrCertificateInvalid, err)
	}
	return nil
}

func certificateFingerprint(leaf *x509.Certificate) string {
	return certutil.Fingerprint(leaf)
}
