package acme

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestConfigResolveCAMulti(t *testing.T) {
	cfg := Config{
		CAs: []CAConfig{
			{Name: "letsencrypt", DirectoryURL: "https://acme-v02.api.letsencrypt.org/directory", Email: "ops@example.com"},
			{Name: "zerossl", DirectoryURL: "https://acme.zerossl.com/v2/DV90", Email: "ops@example.com"},
		},
		DefaultCA: "letsencrypt",
	}

	ca, err := cfg.resolveCA("", "")
	if err != nil {
		t.Fatalf("default CA: %v", err)
	}
	if ca.Name != "letsencrypt" {
		t.Fatalf("default CA = %q, want letsencrypt", ca.Name)
	}
	ca, err = cfg.resolveCA("zerossl", "")
	if err != nil {
		t.Fatalf("by name: %v", err)
	}
	if ca.Name != "zerossl" {
		t.Fatalf("by name = %q, want zerossl", ca.Name)
	}
	ca, err = cfg.resolveCA("", "https://acme-v02.api.letsencrypt.org/directory")
	if err != nil {
		t.Fatalf("by URL: %v", err)
	}
	if ca.Name != "letsencrypt" {
		t.Fatalf("by URL = %q, want letsencrypt", ca.Name)
	}
	if _, err := cfg.resolveCA("missing", ""); err == nil {
		t.Fatal("expected error for unknown CA")
	}
}

func TestConfigValidate(t *testing.T) {
	valid := Config{
		CAs: []CAConfig{
			{Name: "a", DirectoryURL: "https://ca.example/directory", Email: "ops@example.com"},
			{Name: "b", DirectoryURL: "https://ca2.example/directory", Email: "ops@example.com"},
		},
		DefaultCA: "a",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config: %v", err)
	}

	dup := valid
	dup.CAs = append(append([]CAConfig(nil), valid.CAs...), CAConfig{Name: "a", DirectoryURL: "https://ca3.example/dir"})
	if err := dup.Validate(); err == nil {
		t.Fatal("expected duplicate name error")
	}

	badDefault := valid
	badDefault.DefaultCA = "missing"
	if err := badDefault.Validate(); err == nil {
		t.Fatal("expected unknown default error")
	}

	badEAB := Config{CAs: []CAConfig{{Name: "a", DirectoryURL: "https://ca.example/dir", EABKID: "kid"}}}
	if err := badEAB.Validate(); err == nil {
		t.Fatal("expected EAB pair error")
	}
}

func TestNewLegoIssuerWithConfig(t *testing.T) {
	issuer, err := NewLegoIssuerWithConfig(Config{
		CAs: []CAConfig{{Name: "test", DirectoryURL: "https://ca.example/directory", Email: "ops@example.com"}},
	})
	if err != nil {
		t.Fatalf("new issuer: %v", err)
	}
	if issuer == nil {
		t.Fatal("nil issuer")
	}

	if _, err := NewLegoIssuerWithConfig(Config{}); err == nil {
		t.Fatal("expected configuration error")
	}
}

func TestIssueWithoutConfiguration(t *testing.T) {
	issuer := NewLegoIssuer()
	_, err := issuer.Issue(context.Background(), IssueRequest{Names: []string{"example.com"}})
	if err == nil {
		t.Fatal("expected not configured error")
	}
	if err != ErrNotConfigured {
		t.Fatalf("error = %v, want ErrNotConfigured", err)
	}
}

func TestResolveIssueAccountMissing(t *testing.T) {
	store := NewMemoryAccountStore()
	issuer := &LegoIssuer{
		cfg: Config{
			CAs:       []CAConfig{{Name: "test", DirectoryURL: "https://ca.example/directory", Email: "ops@example.com"}},
			DefaultCA: "test",
			Accounts:  store,
			Now:       time.Now,
		},
		accounts: store,
	}
	_, err := issuer.resolveIssueAccount(context.Background(), "acct_missing")
	if err == nil {
		t.Fatal("expected missing account error")
	}
}

func TestIssueMissingAccount(t *testing.T) {
	store := NewMemoryAccountStore()
	issuer := &LegoIssuer{
		cfg: Config{
			CAs:       []CAConfig{{Name: "test", DirectoryURL: "https://ca.example/directory", Email: "ops@example.com"}},
			DefaultCA: "test",
			Accounts:  store,
			Now:       time.Now,
		},
		accounts: store,
	}
	_, err := issuer.Issue(context.Background(), IssueRequest{
		AccountID: "acct_missing",
		Names:     []string{"example.com"},
	})
	if !errors.Is(err, ErrNoAccount) {
		t.Fatalf("error = %v, want ErrNoAccount", err)
	}
}
