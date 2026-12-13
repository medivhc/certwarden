package certrepo

import (
	"testing"
	"time"
)

func TestValidateIssuedLifecycleBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	t.Run("expires exactly now", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(-time.Hour), now)
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate that expires at the validation instant")
		}
	})
	t.Run("one second of remaining life", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(-time.Hour), now.Add(time.Second))
		if _, _, err := validateIssued(fixture.result, names, now); err != nil {
			t.Fatalf("rejected a still-valid certificate: %v", err)
		}
	})
	t.Run("not before exactly within skew", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(nameValidationSkew), now.Add(24*time.Hour))
		if _, _, err := validateIssued(fixture.result, names, now); err != nil {
			t.Fatalf("rejected NotBefore at the skew boundary: %v", err)
		}
	})
	t.Run("not before beyond skew", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(nameValidationSkew+time.Second), now.Add(24*time.Hour))
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate that is not valid yet")
		}
	})
}
