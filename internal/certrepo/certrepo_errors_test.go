package certrepo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// TestSaveIssuedValidationClassifiesSharedError proves that certrepo surfaces
// the same validation class as the ACME issuer, so callers can treat both
// boundaries uniformly.
func TestSaveIssuedValidationClassifiesSharedError(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	now := svc.now()
	base := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))

	_, err := svc.SaveIssued(context.Background(), base.result, IssueMeta{
		PrimaryDomain: "other.example",
		Names:         []string{"other.example"},
		KeyType:       protocol.KeyTypeECDSAP256,
	})
	if err == nil {
		t.Fatal("expected a SAN mismatch")
	}
	if !errors.Is(err, certutil.ErrInvalid) {
		t.Fatalf("error = %v, want certutil.ErrInvalid", err)
	}

	if _, err := normalizeNames(nil); !errors.Is(err, certutil.ErrInvalid) {
		t.Fatalf("normalizeNames(nil) = %v, want certutil.ErrInvalid", err)
	}
	if _, err := parseLeaf([]byte("not pem")); !errors.Is(err, certutil.ErrInvalid) {
		t.Fatalf("parseLeaf(bad) = %v, want certutil.ErrInvalid", err)
	}
}
