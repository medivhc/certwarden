package certrepo

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func TestSaveIssuedRejectsUnsafeValidationResults(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newTestService(t)
	now := svc.now()
	meta := IssueMeta{
		PrimaryDomain: "example.com",
		Names:         []string{"example.com"},
		KeyType:       protocol.KeyTypeECDSAP256,
	}

	t.Run("fullchain leaf mismatch", func(t *testing.T) {
		fix := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
		other := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
		fix.result.FullchainPEM = other.result.FullchainPEM
		_, err := svc.SaveIssued(ctx, fix.result, meta)
		if err == nil || !strings.Contains(err.Error(), "fullchain leaf") {
			t.Fatalf("error = %v, want fullchain leaf mismatch", err)
		}
		if !errors.Is(err, certutil.ErrInvalid) {
			t.Fatalf("error = %v, want certutil.ErrInvalid", err)
		}
	})

	t.Run("fullchain trailing garbage", func(t *testing.T) {
		fix := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
		fix.result.FullchainPEM = append(append([]byte(nil), fix.result.FullchainPEM...), []byte("GARBAGE")...)
		if _, err := svc.SaveIssued(ctx, fix.result, meta); !errors.Is(err, certutil.ErrInvalid) {
			t.Fatalf("error = %v, want certutil.ErrInvalid", err)
		}
	})

	t.Run("inverted validity", func(t *testing.T) {
		fix := makeIssued(t, []string{"example.com"}, now.Add(time.Hour), now.Add(-time.Hour))
		if _, err := svc.SaveIssued(ctx, fix.result, meta); !errors.Is(err, certutil.ErrInvalid) {
			t.Fatalf("error = %v, want certutil.ErrInvalid", err)
		}
	})

	t.Run("excessive lifetime", func(t *testing.T) {
		fix := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(900*24*time.Hour))
		if _, err := svc.SaveIssued(ctx, fix.result, meta); !errors.Is(err, certutil.ErrInvalid) {
			t.Fatalf("error = %v, want certutil.ErrInvalid", err)
		}
	})

	t.Run("valid result still saves", func(t *testing.T) {
		fix := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
		if _, err := svc.SaveIssued(ctx, fix.result, meta); err != nil {
			t.Fatalf("SaveIssued: %v", err)
		}
	})
}
