package acme

import (
	"errors"
	"testing"
	"time"
)

func TestValidateIssuedRejectsInvalidValidityWindows(t *testing.T) {
	now := time.Now().UTC()
	names := []string{"example.com"}

	t.Run("inverted window", func(t *testing.T) {
		certPEM, chainPEM, keyPEM, roots := generateTestChain(t, names, now.Add(2*time.Minute), now.Add(time.Minute))
		if _, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("error = %v, want ErrCertificateInvalid", err)
		}
	})
	t.Run("lifetime beyond maximum", func(t *testing.T) {
		certPEM, chainPEM, keyPEM, roots := generateTestChain(t, names, now.Add(-time.Hour), now.Add(826*24*time.Hour))
		if _, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now); !errors.Is(err, ErrCertificateInvalid) {
			t.Fatalf("error = %v, want ErrCertificateInvalid", err)
		}
	})
}
