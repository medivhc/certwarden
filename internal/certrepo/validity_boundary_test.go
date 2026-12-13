package certrepo

import (
	"testing"
	"time"
)

func TestValidateIssuedRejectsInvalidValidityWindows(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	t.Run("inverted window", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(2*time.Minute), now.Add(time.Minute))
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate whose NotBefore is after NotAfter")
		}
	})
	t.Run("lifetime beyond maximum", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(-time.Hour), now.Add(826*24*time.Hour))
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate with an implausibly long lifetime")
		}
	})
}
