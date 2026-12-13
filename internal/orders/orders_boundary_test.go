package orders

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// TestCreateRejectsMalformedNames proves the API/order boundary applies the
// same DNS validation as the issuer and repository instead of deferring the
// failure until the ACME round trip.
func TestCreateRejectsMalformedNames(t *testing.T) {
	st := orderTestStore(t)
	worker := newOrderWorker(t, st, &fakeIssuer{}, &fakeSaver{}, Options{})

	cases := map[string][]string{
		"empty label":        {"a..b"},
		"double wildcard":    {"*.*.example.com"},
		"underscore":         {"bad_name.example"},
		"control character":  {"exam\nple.com"},
		"overlong label":     {strings.Repeat("a", 64) + ".example.com"},
		"leading hyphen":     {"-bad.example.com"},
		"wildcard in middle": {"www.*.example.com"},
	}
	for name, names := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := worker.Create(context.Background(), CreateRequest{
				Names:         names,
				ChallengeType: protocol.ChallengeHTTP01,
			})
			if !errors.Is(err, ErrInvalidOrder) {
				t.Fatalf("Create(%v) error = %v, want ErrInvalidOrder", names, err)
			}
			if !errors.Is(err, certutil.ErrInvalid) {
				t.Fatalf("Create(%v) error = %v, want certutil.ErrInvalid", names, err)
			}
		})
	}
}

func TestCreateSkipsBlankNamesAndNormalizes(t *testing.T) {
	st := orderTestStore(t)
	worker := newOrderWorker(t, st, &fakeIssuer{}, &fakeSaver{}, Options{})

	order, err := worker.Create(context.Background(), CreateRequest{
		Names:         []string{" Example.COM. ", "", "  ", "example.com", "www.example.com"},
		ChallengeType: protocol.ChallengeHTTP01,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := []string{"example.com", "www.example.com"}
	if len(order.Domains) != len(want) {
		t.Fatalf("domains = %v, want %v", order.Domains, want)
	}
	for i := range want {
		if order.Domains[i] != want[i] {
			t.Fatalf("domains = %v, want %v", order.Domains, want)
		}
	}
}
