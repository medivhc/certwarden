package acme

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMemoryAccountStore(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryAccountStore()
	account := &StoredAccount{
		ID:            "acct_1",
		CAName:        "letsencrypt",
		DirectoryURL:  "https://ca.example/directory",
		Email:         "ops@example.com",
		KID:           "https://ca.example/acct/1",
		PrivateKeyPEM: []byte("secret"),
		CreatedAt:     time.Now(),
	}
	if err := store.Save(ctx, account); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := store.Get(ctx, account.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Email != account.Email || got.KID != account.KID {
		t.Fatalf("get = %+v, want %+v", got, account)
	}
	got.PrivateKeyPEM[0] = 'X'
	again, _ := store.Get(ctx, account.ID)
	if string(again.PrivateKeyPEM) != "secret" {
		t.Fatal("store returned aliased private key")
	}

	byEmail, err := store.FindByCAEmail(ctx, account.CAName, account.Email)
	if err != nil {
		t.Fatalf("find by email: %v", err)
	}
	if byEmail.ID != account.ID {
		t.Fatalf("find ID = %q, want %q", byEmail.ID, account.ID)
	}

	if _, err := store.Get(ctx, "missing"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("missing get error = %v, want ErrAccountNotFound", err)
	}
	if _, err := store.FindByCAEmail(ctx, "missing", "nobody@example.com"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("missing find error = %v, want ErrAccountNotFound", err)
	}
}

func TestNewAccountID(t *testing.T) {
	seen := make(map[string]struct{})
	for i := 0; i < 32; i++ {
		id, err := newAccountID()
		if err != nil {
			t.Fatalf("newAccountID: %v", err)
		}
		if len(id) < len("acct_")+16 {
			t.Fatalf("id too short: %q", id)
		}
		if _, ok := seen[id]; ok {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = struct{}{}
	}
}
