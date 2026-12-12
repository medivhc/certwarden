package acme

import (
	"errors"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/certutil"
)

// TestValidationErrorsShareCertutilClass proves the ACME issuer and certrepo
// agree on the validation error class while ACME keeps its public sentinel.
func TestValidationErrorsShareCertutilClass(t *testing.T) {
	now := time.Now().UTC()
	certPEM, chainPEM, keyPEM, roots := generateTestChain(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(24*time.Hour))

	_, err := validateIssued(certPEM, chainPEM, keyPEM, []string{"other.example"}, roots, now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("error = %v, want ErrCertificateInvalid", err)
	}
	if !errors.Is(err, certutil.ErrInvalid) {
		t.Fatalf("error = %v, want certutil.ErrInvalid", err)
	}

	if _, err := normalizeNames([]string{""}); !errors.Is(err, certutil.ErrInvalid) {
		t.Fatalf("normalizeNames error = %v, want certutil.ErrInvalid", err)
	}
}
