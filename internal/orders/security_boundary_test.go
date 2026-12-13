package orders

import (
	"context"
	"errors"
	"testing"
)

// TestCreateRejectsInvalidNames ensures operator-supplied names pass through the
// shared certificate-name validation instead of being stored verbatim. Without
// this, an order could carry whitespace, path characters, IP literals, or
// misplaced wildcards all the way to the ACME client.
func TestCreateRejectsInvalidNames(t *testing.T) {
	worker := newOrderWorker(t, orderTestStore(t), &fakeIssuer{}, &fakeSaver{}, Options{})
	cases := map[string][]string{
		"space":            {"bad name.example"},
		"path traversal":   {"../../etc/passwd"},
		"slash":            {"foo/bar.example"},
		"nul":              {"exa\x00mple.com"},
		"ip literal":       {"192.0.2.10"},
		"empty label":      {"foo..example.com"},
		"middle wildcard":  {"foo.*.example.com"},
		"double wildcard":  {"*.*.example.com"},
		"underscore":       {"_dmarc.example.com"},
		"leading hyphen":   {"-bad.example.com"},
		"trailing hyphen":  {"bad-.example.com"},
		"only blanks":      {" ", "\t"},
		"empty name entry": {""},
	}
	for name, names := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := worker.Create(context.Background(), CreateRequest{Names: names}); err == nil {
				t.Fatalf("Create(%q) accepted invalid names", names)
			} else if !errors.Is(err, ErrInvalidOrder) {
				t.Fatalf("Create(%q) error = %v, want ErrInvalidOrder", names, err)
			}
		})
	}
}

// TestCreateNormalizesNames checks the accepted edges: canonicalisation,
// de-duplication, and dropping blank entries that clients commonly include.
func TestCreateNormalizesNames(t *testing.T) {
	worker := newOrderWorker(t, orderTestStore(t), &fakeIssuer{}, &fakeSaver{}, Options{})
	order, err := worker.Create(context.Background(), CreateRequest{
		Names: []string{" Example.COM. ", "  ", "example.com", "*.example.com"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := []string{"example.com", "*.example.com"}
	if len(order.Domains) != len(want) {
		t.Fatalf("domains = %v, want %v", order.Domains, want)
	}
	for i := range want {
		if order.Domains[i] != want[i] {
			t.Fatalf("domains = %v, want %v", order.Domains, want)
		}
	}
}
