package acme

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/store"
)

func testAccountStore(t *testing.T) (*PersistedAccountStore, *store.SQLiteStore) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	raw := make([]byte, cryptox.MasterKeySize)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand: %v", err)
	}
	keyPath := filepath.Join(dir, "master.key")
	if err := os.WriteFile(keyPath, raw, 0o600); err != nil {
		t.Fatalf("write master key: %v", err)
	}
	master, err := cryptox.LoadMasterKey(keyPath)
	if err != nil {
		t.Fatalf("LoadMasterKey: %v", err)
	}
	accounts, err := NewPersistedAccountStore(st, master, dir)
	if err != nil {
		t.Fatalf("NewPersistedAccountStore: %v", err)
	}
	return accounts, st
}

func TestPersistedAccountStoreRoundTripAndReuse(t *testing.T) {
	accounts, st := testAccountStore(t)
	ctx := context.Background()
	account := &StoredAccount{
		ID:            "acct_test",
		CAName:        "pebble",
		DirectoryURL:  "https://localhost:14000/dir",
		Email:         "ops@example.com",
		KID:           "https://localhost:14000/my-account/1",
		PrivateKeyPEM: []byte("-----BEGIN EC PRIVATE KEY-----\nsecret\n-----END EC PRIVATE KEY-----\n"),
	}
	if err := accounts.Save(ctx, account); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := accounts.Get(ctx, account.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got.PrivateKeyPEM) != string(account.PrivateKeyPEM) || got.KID != account.KID {
		t.Fatalf("account round trip = %+v", got)
	}
	found, err := accounts.FindByCAEmail(ctx, account.CAName, account.Email)
	if err != nil {
		t.Fatalf("FindByCAEmail: %v", err)
	}
	if found.ID != account.ID {
		t.Fatalf("found %q, want %q", found.ID, account.ID)
	}
	row, err := st.GetAccount(ctx, account.ID)
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	raw, err := os.ReadFile(row.AccountKeyEncPath)
	if err != nil {
		t.Fatalf("read encrypted key: %v", err)
	}
	if string(raw) == string(account.PrivateKeyPEM) {
		t.Fatal("account private key was stored in plaintext")
	}

	// Saving the same id again updates the existing row instead of failing on
	// the primary key.
	account.KID = "https://localhost:14000/my-account/2"
	if err := accounts.Save(ctx, account); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	updated, err := st.GetAccount(ctx, account.ID)
	if err != nil {
		t.Fatalf("GetAccount after update: %v", err)
	}
	if updated.KID != account.KID {
		t.Fatalf("KID = %q, want %q", updated.KID, account.KID)
	}
}

func TestPersistedAccountStoreNotFound(t *testing.T) {
	accounts, _ := testAccountStore(t)
	if _, err := accounts.Get(context.Background(), "acct_missing"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("Get missing = %v, want ErrAccountNotFound", err)
	}
	if _, err := accounts.FindByCAEmail(context.Background(), "missing", "x@example.com"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("Find missing = %v, want ErrAccountNotFound", err)
	}
}
