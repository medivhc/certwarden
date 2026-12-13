package auth

import "testing"

// TestCoversWildcardBoundaries pins the wildcard semantics used when
// authorising certificate names against grants. A wildcard must cover exactly
// one label and never the parent domain or a multi-label descendant.
func TestCoversWildcardBoundaries(t *testing.T) {
	tests := []struct {
		pattern string
		name    string
		want    bool
	}{
		{"example.com", "example.com", true},
		{"example.com", "www.example.com", false},
		{"*.example.com", "www.example.com", true},
		{"*.example.com", "a.b.example.com", false},
		{"*.example.com", "example.com", false},
		{"*.example.com", "evilexample.com", false},
		{"*.example.com", "www.example.com.evil", false},
		{"*.example.com.", "www.example.com.", true},
		{"*.*.example.com", "a.b.example.com", false},
		{"*.", "example.com", false},
		{"", "example.com", false},
	}
	for _, tc := range tests {
		if got := Covers(tc.pattern, tc.name); got != tc.want {
			t.Fatalf("Covers(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

// TestAuthorizedRequiresEveryName documents that a grant for one name never
// authorises a certificate covering additional names.
func TestAuthorizedRequiresEveryName(t *testing.T) {
	if Authorized([]string{"example.com"}, []string{"example.com"}) != true {
		t.Fatal("exact grant should authorise an exact name")
	}
	if Authorized([]string{"example.com"}, []string{"example.com", "www.example.com"}) {
		t.Fatal("exact grant authorised an additional name")
	}
	if Authorized([]string{"*.example.com"}, []string{"a.example.com", "b.example.com"}) != true {
		t.Fatal("wildcard grant should authorise single-label names")
	}
	if Authorized([]string{"*.example.com"}, []string{"a.b.example.com"}) {
		t.Fatal("wildcard grant authorised a multi-label name")
	}
}
