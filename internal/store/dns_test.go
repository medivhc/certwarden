package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

func TestDNSProviderAndDomainUpsertLifecycle(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/certwarden.db")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	created := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	provider := &model.DNSProvider{
		Name:      "cf",
		Kind:      "cloudflare",
		ConfigEnc: []byte("CC1.v1.nonce.ciphertext"),
		CreatedAt: created,
		UpdatedAt: created,
	}
	if err := st.UpsertDNSProvider(ctx, provider); err != nil {
		t.Fatalf("UpsertDNSProvider create: %v", err)
	}
	updatedAt := created.Add(time.Hour)
	if err := st.UpsertDNSProvider(ctx, &model.DNSProvider{
		Name:      "cf",
		Kind:      "cloudflare",
		ConfigEnc: []byte("CC1.v1.next.updated"),
		CreatedAt: updatedAt,
		UpdatedAt: updatedAt,
	}); err != nil {
		t.Fatalf("UpsertDNSProvider update: %v", err)
	}
	got, err := st.GetDNSProvider(ctx, "cf")
	if err != nil {
		t.Fatalf("GetDNSProvider: %v", err)
	}
	if string(got.ConfigEnc) != "CC1.v1.next.updated" || !got.CreatedAt.Equal(created) || !got.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("updated provider = %+v", got)
	}
	if _, err := st.GetDNSProvider(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing provider error = %v, want ErrNotFound", err)
	}
	if err := st.UpsertDNSProvider(ctx, &model.DNSProvider{Name: "manual", Kind: "manual"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("provider without config error = %v, want ErrInvalid", err)
	}

	domain := &model.Domain{
		Name:        "api.example.com",
		Zone:        "example.com",
		DNSProvider: "cf",
		CreatedAt:   created,
		Notes:       "edge",
	}
	if err := st.UpsertDomain(ctx, domain); err != nil {
		t.Fatalf("UpsertDomain create: %v", err)
	}
	if err := st.UpsertDomain(ctx, &model.Domain{
		Name:        "api.example.com",
		Zone:        "example.com",
		DNSProvider: "cf",
		CreatedAt:   updatedAt,
		Notes:       "edge updated",
	}); err != nil {
		t.Fatalf("UpsertDomain update: %v", err)
	}
	gotDomain, err := st.GetDomain(ctx, "api.example.com")
	if err != nil {
		t.Fatalf("GetDomain: %v", err)
	}
	if gotDomain.Notes != "edge updated" || !gotDomain.CreatedAt.Equal(created) || gotDomain.DNSProvider != "cf" {
		t.Fatalf("updated domain = %+v", gotDomain)
	}
	if _, err := st.GetDomain(ctx, "missing.example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing domain error = %v, want ErrNotFound", err)
	}
	if err := st.UpsertDomain(ctx, &model.Domain{Name: "orphan.example.com", Zone: "example.com", DNSProvider: "missing"}); err == nil {
		t.Fatal("domain with unknown provider was accepted")
	}

	providers, err := st.ListDNSProviders(ctx)
	if err != nil || len(providers) != 1 || providers[0].Name != "cf" {
		t.Fatalf("ListDNSProviders = %+v, %v", providers, err)
	}
	domains, err := st.ListDomains(ctx)
	if err != nil || len(domains) != 1 || domains[0].Name != "api.example.com" {
		t.Fatalf("ListDomains = %+v, %v", domains, err)
	}
}
