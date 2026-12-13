package acme

import (
	"crypto/x509"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestValidateIssuedRejectsUntrustedChain covers the chain verification branch:
// a well-formed leaf and chain that do not anchor in the supplied roots must be
// rejected instead of being returned to the caller.
func TestValidateIssuedRejectsUntrustedChain(t *testing.T) {
	now := time.Now().UTC()
	names := []string{"example.com"}
	certPEM, chainPEM, keyPEM, roots := issuedMaterial(t, names, now.Add(-time.Hour), now.Add(24*time.Hour), nil)
	if _, err := validateIssued(certPEM, chainPEM, keyPEM, names, roots, now); err != nil {
		t.Fatalf("valid chain rejected: %v", err)
	}

	_, err := validateIssued(certPEM, chainPEM, keyPEM, names, x509.NewCertPool(), now)
	if !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("untrusted chain error = %v, want ErrCertificateInvalid", err)
	}
	if !strings.Contains(err.Error(), "verify chain") {
		t.Fatalf("untrusted chain error = %v, want verify chain context", err)
	}
}

// TestHasServerAuth keeps the helper's negative branch covered. It is also the
// single place that decides whether an EKU list is acceptable for a TLS server
// certificate.
func TestHasServerAuth(t *testing.T) {
	tests := []struct {
		name  string
		usage []x509.ExtKeyUsage
		want  bool
	}{
		{"empty", nil, false},
		{"server auth", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, true},
		{"any", []x509.ExtKeyUsage{x509.ExtKeyUsageAny}, true},
		{"client auth only", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, false},
		{"mixed", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasServerAuth(tc.usage); got != tc.want {
				t.Fatalf("hasServerAuth(%v) = %v, want %v", tc.usage, got, tc.want)
			}
		})
	}
}
