package store

import (
	"context"
	"errors"
	"testing"

	"github.com/medivhc/certwarden/internal/model"
)

func TestFindAndUpdateAccount(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	account := seedAccount(t, s)

	found, err := s.FindAccountByCAEmail(ctx, account.CAName, account.Email)
	if err != nil {
		t.Fatalf("FindAccountByCAEmail: %v", err)
	}
	if found.ID != account.ID || found.DirectoryURL != account.DirectoryURL {
		t.Fatalf("found = %+v", found)
	}
	if _, err := s.FindAccountByCAEmail(ctx, account.CAName, "other@example.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing account error = %v, want ErrNotFound", err)
	}

	found.KID = "https://acme.example/account/2"
	found.AccountKeyEncPath = "/data/acme/key-2.pem.enc"
	if err := s.UpdateAccount(ctx, found); err != nil {
		t.Fatalf("UpdateAccount: %v", err)
	}
	updated, err := s.GetAccount(ctx, account.ID)
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	if updated.KID != found.KID || updated.AccountKeyEncPath != found.AccountKeyEncPath {
		t.Fatalf("updated = %+v", updated)
	}
	if err := s.UpdateAccount(ctx, &model.ACMEAccount{ID: "acct_missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing account update = %v, want ErrNotFound", err)
	}
}
