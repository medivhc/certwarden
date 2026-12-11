package acme

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/go-acme/lego/v4/certcrypto"
	"github.com/medivhc/certwarden/internal/model"
)

func TestEncodeEABHMAC(t *testing.T) {
	raw := []byte{0x01, 0x02, 0xff, 0x00, 0x10}
	want := base64.RawURLEncoding.EncodeToString(raw)
	if got := encodeEABHMAC(raw); got != want {
		t.Fatalf("raw hmac = %q, want %q", got, want)
	}
	if got := encodeEABHMAC([]byte(want + "\n")); got != want {
		t.Fatalf("encoded hmac = %q, want %q", got, want)
	}
	// Standard padded base64 is normalized to raw-url base64.
	std := base64.StdEncoding.EncodeToString(raw)
	if got := encodeEABHMAC([]byte(std)); got != want {
		t.Fatalf("std hmac = %q, want %q", got, want)
	}
}

func TestDefaultAccountUsesConfiguredID(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryAccountStore()
	key, err := certcrypto.GeneratePrivateKey(certcrypto.EC256)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	account := &StoredAccount{
		ID:            "acct_chosen",
		CAName:        "other",
		DirectoryURL:  "https://other.example/directory",
		Email:         "ops@example.com",
		KID:           "https://other.example/acct/1",
		PrivateKeyPEM: certcrypto.PEMEncode(key),
		CreatedAt:     time.Now(),
	}
	if err := store.Save(ctx, account); err != nil {
		t.Fatalf("save: %v", err)
	}
	issuer := &LegoIssuer{
		cfg: Config{
			CAs:              []CAConfig{{Name: "default", DirectoryURL: "https://ca.example/directory", Email: "other@example.com"}},
			DefaultCA:        "default",
			DefaultAccountID: account.ID,
			Accounts:         store,
		},
		accounts: store,
	}
	got, err := issuer.defaultAccount(ctx)
	if err != nil {
		t.Fatalf("defaultAccount: %v", err)
	}
	if got.ID != account.ID {
		t.Fatalf("account = %q, want %q", got.ID, account.ID)
	}
}

func TestUserFromStoredRequiresRegistration(t *testing.T) {
	key, err := certcrypto.GeneratePrivateKey(certcrypto.EC256)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	account := &StoredAccount{ID: "acct_1", PrivateKeyPEM: certcrypto.PEMEncode(key)}
	if _, err := userFromStored(account); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("error = %v, want ErrNoAccount", err)
	}
}

func TestRevokeAccountUsesSelector(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryAccountStore()
	key, err := certcrypto.GeneratePrivateKey(certcrypto.EC256)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	selected := &StoredAccount{
		ID:            "acct_selected",
		CAName:        "secondary",
		DirectoryURL:  "https://secondary.example/directory",
		Email:         "secondary@example.com",
		KID:           "https://secondary.example/acct/1",
		PrivateKeyPEM: certcrypto.PEMEncode(key),
	}
	if err := store.Save(ctx, selected); err != nil {
		t.Fatalf("save: %v", err)
	}
	issuer := &LegoIssuer{
		cfg: Config{
			CAs:       []CAConfig{{Name: "default", DirectoryURL: "https://ca.example/directory", Email: "ops@example.com"}},
			DefaultCA: "default",
			Accounts:  store,
			AccountForCertificate: func(_ context.Context, cert *model.Certificate) (string, error) {
				if cert.ID != "cert_1" {
					t.Fatalf("certificate ID = %q, want cert_1", cert.ID)
				}
				return selected.ID, nil
			},
		},
		accounts: store,
	}
	got, err := issuer.revokeAccount(ctx, &model.Certificate{ID: "cert_1"})
	if err != nil {
		t.Fatalf("revokeAccount: %v", err)
	}
	if got.ID != selected.ID {
		t.Fatalf("account = %q, want %q", got.ID, selected.ID)
	}
}
