package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

func storedDNSMasterKey(t *testing.T) *cryptox.MasterKey {
	t.Helper()
	key := &cryptox.MasterKey{ID: "v1"}
	for i := range key.Key {
		key.Key[i] = byte(255 - i)
	}
	return key
}

func openStoredDNSTestStore(t *testing.T, master *cryptox.MasterKey, name string, cfg dns.ManagedConfig) *store.SQLiteStore {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/certwarden.db")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	plain, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	encrypted, err := master.EncryptConfig(name, cfg.Kind, plain)
	if err != nil {
		t.Fatalf("EncryptConfig: %v", err)
	}
	if err := st.UpsertDNSProvider(ctx, &model.DNSProvider{
		Name:      name,
		Kind:      cfg.Kind,
		ConfigEnc: encrypted,
	}); err != nil {
		t.Fatalf("UpsertDNSProvider: %v", err)
	}
	return st
}

func TestRegisterStoredDNSProvidersRegistersDecryptedConfig(t *testing.T) {
	master := storedDNSMasterKey(t)
	cfg := dns.ManagedConfig{
		Name:     "cf",
		Kind:     "cloudflare",
		Zone:     "example.com",
		Timeout:  "5s",
		APIToken: "stored-secret",
		APIURL:   "http://127.0.0.1:1",
	}
	st := openStoredDNSTestStore(t, master, "cf", cfg)
	factory := dns.NewFactory()
	if err := registerStoredDNSProviders(context.Background(), st, master, factory); err != nil {
		t.Fatalf("registerStoredDNSProviders: %v", err)
	}
	provider, err := factory.Resolve(context.Background(), "cf")
	if err != nil {
		t.Fatalf("Resolve stored provider: %v", err)
	}
	if provider == nil {
		t.Fatal("Resolve returned nil provider")
	}
}

func TestRegisterStoredDNSProvidersRejectsWrongMasterKey(t *testing.T) {
	master := storedDNSMasterKey(t)
	st := openStoredDNSTestStore(t, master, "manual-test", dns.ManagedConfig{Name: "manual-test", Kind: "manual"})
	wrong := storedDNSMasterKey(t)
	wrong.Key[0] ^= 0xff
	err := registerStoredDNSProviders(context.Background(), st, wrong, dns.NewFactory())
	if err == nil || !strings.Contains(err.Error(), "decrypt dns provider manual-test") {
		t.Fatalf("registerStoredDNSProviders error = %v, want decrypt failure", err)
	}
}
