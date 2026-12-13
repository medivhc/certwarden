package orders

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// TestCreateRejectsBoundaryNames verifies that the order API applies the same
// DNS-name validation as the issuer and repository. Previously the worker kept
// its own weaker normalizer, so names such as "a..b", "*.com" or a 300-byte
// label were queued and only failed after an ACME round trip.
func TestCreateRejectsBoundaryNames(t *testing.T) {
	tests := []struct {
		name  string
		names []string
	}{
		{"nil", nil},
		{"empty list", []string{}},
		{"empty entry", []string{""}},
		{"whitespace entry", []string{"  "}},
		{"empty entry among valid", []string{"example.com", ""}},
		{"double dot", []string{"a..example.com"}},
		{"bare wildcard", []string{"*"}},
		{"double wildcard", []string{"*.*.example.com"}},
		{"wildcard inside label", []string{"a*.example.com"}},
		{"space", []string{"bad domain.example"}},
		{"nul byte", []string{"bad\x00.example"}},
		{"path traversal", []string{"example.com/../../etc/passwd"}},
		{"leading hyphen", []string{"-bad.example"}},
		{"oversized label", []string{strings.Repeat("a", 64) + ".example"}},
		{"ip literal", []string{"192.0.2.1"}},
		{"underscore", []string{"_acme-challenge.example.com"}},
	}
	worker := newOrderWorker(t, orderTestStore(t), &fakeIssuer{}, &fakeSaver{}, Options{})
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := worker.Create(context.Background(), CreateRequest{
				Names:         tc.names,
				ChallengeType: protocol.ChallengeHTTP01,
			})
			if err == nil {
				t.Fatalf("Create(%q) accepted invalid names", tc.names)
			}
			if !errors.Is(err, ErrInvalidOrder) {
				t.Fatalf("Create(%q) error = %v, want ErrInvalidOrder", tc.names, err)
			}
		})
	}
}

// TestCreateNormalizesValidNames keeps the accepted-input behaviour aligned
// with certutil (case folding, trailing dot, de-duplication, wildcards).
func TestCreateNormalizesValidNames(t *testing.T) {
	worker := newOrderWorker(t, orderTestStore(t), &fakeIssuer{}, &fakeSaver{}, Options{})
	order, err := worker.Create(context.Background(), CreateRequest{
		Names:         []string{" Example.COM. ", "www.example.com", "EXAMPLE.com", "*.api.example.com"},
		ChallengeType: protocol.ChallengeDNS01,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got := strings.Join(order.Domains, ",")
	want := "example.com,www.example.com,*.api.example.com"
	if got != want {
		t.Fatalf("domains = %q, want %q", got, want)
	}
	for _, name := range order.Domains {
		if _, err := certutil.NormalizeNames([]string{name}); err != nil {
			t.Fatalf("stored domain %q is not accepted by certutil: %v", name, err)
		}
	}
}
