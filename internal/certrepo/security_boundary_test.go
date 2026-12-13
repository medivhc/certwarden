package certrepo

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/pkg/protocol"
)

// TestValidateIssuedFullchainIntegrity covers the fullchain field, which is
// persisted and served verbatim: it must contain exactly the validated leaf and
// chain, never a substituted certificate or trailing junk.
func TestValidateIssuedFullchainIntegrity(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}
	base := makeIssued(t, names, now.Add(-time.Hour), now.Add(24*time.Hour))
	other := makeIssued(t, []string{"other.example"}, now.Add(-time.Hour), now.Add(24*time.Hour))

	t.Run("different leaf", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = other.result.FullchainPEM
		if _, _, err := validateIssued(&result, names, now); err == nil {
			t.Fatal("accepted a fullchain whose leaf is a different certificate")
		}
	})
	t.Run("different chain entry", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = append(append([]byte(nil), base.result.CertPEM...), other.result.ChainPEM...)
		if _, _, err := validateIssued(&result, names, now); err == nil {
			t.Fatal("accepted a fullchain whose chain differs from chain.pem")
		}
	})
	t.Run("trailing garbage", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = append(append([]byte(nil), base.result.FullchainPEM...), []byte("garbage")...)
		if _, _, err := validateIssued(&result, names, now); err == nil {
			t.Fatal("accepted a fullchain with trailing garbage")
		}
	})
	t.Run("omitted fullchain is derived", func(t *testing.T) {
		result := *base.result
		result.FullchainPEM = nil
		if _, fullchain, err := validateIssued(&result, names, now); err != nil {
			t.Fatalf("rejected a result that omits the derived fullchain: %v", err)
		} else if len(fullchain) == 0 {
			t.Fatal("derived fullchain is empty")
		}
	})
}

// TestValidateIssuedDuplicateSAN checks that a duplicated SAN fails closed even
// when the requested set itself is a set of one.
func TestValidateIssuedDuplicateSAN(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	fixture := makeIssued(t, []string{"example.com", "example.com"}, now.Add(-time.Hour), now.Add(24*time.Hour))
	if _, _, err := validateIssued(fixture.result, []string{"example.com"}, now); err == nil {
		t.Fatal("accepted a certificate with a duplicated SAN")
	}
}

// TestSaveIssuedRejectsUnsafeCertificateID covers path/filename injection from
// an operator- or client-supplied ID before any directory is created.
func TestSaveIssuedRejectsUnsafeCertificateID(t *testing.T) {
	ctx := context.Background()
	svc, _, _, dataDir := newTestService(t)
	now := svc.now()
	cases := []string{
		"cert_../../escape",
		"cert_/etc/passwd",
		`cert_..\escape`,
		"cert_",
		"cert_ABCDEF",
		"cert_" + strings.Repeat("a", 20) + "/x",
	}
	for _, id := range cases {
		t.Run(id, func(t *testing.T) {
			fixture := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(24*time.Hour))
			meta := IssueMeta{
				CertificateID: id,
				PrimaryDomain: "example.com",
				Names:         []string{"example.com"},
				KeyType:       protocol.KeyTypeECDSAP256,
			}
			_, err := svc.SaveIssued(ctx, fixture.result, meta)
			if err == nil {
				t.Fatalf("SaveIssued accepted unsafe certificate id %q", id)
			}
			if !strings.Contains(err.Error(), "invalid certificate id") {
				t.Fatalf("error = %v, want invalid certificate id", err)
			}
			// Validation must fail before any version directory is created.
			if _, statErr := os.Stat(filepath.Join(dataDir, "certs")); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("certs directory exists after a rejected id (stat error %v)", statErr)
			}
		})
	}
}
