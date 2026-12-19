package dns

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestManagedProviderConfigUsesInlineCredentials(t *testing.T) {
	cfg, err := ManagedProviderConfig(ManagedConfig{
		Name:     "cf",
		Kind:     "cloudflare",
		Zone:     "example.com.",
		Timeout:  "5s",
		APIToken: "token-value",
		APIURL:   "http://127.0.0.1:1",
	})
	if err != nil {
		t.Fatalf("ManagedProviderConfig cloudflare: %v", err)
	}
	if cfg.Timeout <= 0 || len(cfg.Credentials) == 0 {
		t.Fatalf("cloudflare runtime config = %+v", cfg)
	}
	factory := NewFactory()
	if err := factory.Register(cfg); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if _, err := factory.Resolve(context.Background(), "cf"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	rfc, err := ManagedProviderConfig(ManagedConfig{
		Name:          "bind",
		Kind:          "rfc2136",
		Zone:          "example.com",
		Nameserver:    "127.0.0.1:53",
		TSIGKeyName:   "certwarden.",
		TSIGSecret:    "c2VjcmV0",
		TSIGAlgorithm: "hmac-sha256",
		TTL:           60,
	})
	if err != nil {
		t.Fatalf("ManagedProviderConfig rfc2136: %v", err)
	}
	var rfcCreds rfc2136Credentials
	if err := json.Unmarshal(rfc.Credentials, &rfcCreds); err != nil {
		t.Fatalf("decode rfc2136 inline credentials: %v", err)
	}
	if rfcCreds.Nameserver != "127.0.0.1:53" || rfcCreds.TTL != 60 {
		t.Fatalf("rfc2136 credentials = %+v", rfcCreds)
	}

	adns, err := ManagedProviderConfig(ManagedConfig{
		Name:       "adns",
		Kind:       "acmedns",
		Username:   "user",
		Password:   "pass",
		Subdomain:  "sub",
		FullDomain: "sub.acme-dns.io",
		ServerURL:  "http://127.0.0.1:1",
	})
	if err != nil {
		t.Fatalf("ManagedProviderConfig acmedns: %v", err)
	}
	if _, err := newACMEDNS(adns); err != nil {
		t.Fatalf("newACMEDNS from inline credentials: %v", err)
	}

	if _, err := ManagedProviderConfig(ManagedConfig{Name: "cf", Kind: "cloudflare", Zone: "example.com"}); err != nil {
		// Missing credentials are rejected when the provider is constructed,
		// not while translating the struct.
		t.Fatalf("ManagedProviderConfig should only serialize fields: %v", err)
	}
	if _, err := NewFactory().NewProvider(context.Background(), ProviderConfig{
		Name: "cf", Kind: ProviderCloudflare, Zone: "example.com", Credentials: []byte("CF_API_TOKEN=x"),
	}); err != nil {
		t.Fatalf("cloudflare with inline token: %v", err)
	}

	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		script := filepath.Join(dir, "hook.sh")
		if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatalf("write script: %v", err)
		}
		execCfg, err := ManagedProviderConfig(ManagedConfig{
			Name:    "hook",
			Kind:    "exec",
			Present: []string{script},
			Cleanup: []string{script},
		})
		if err != nil {
			t.Fatalf("ManagedProviderConfig exec: %v", err)
		}
		if _, err := newExec(execCfg); err != nil {
			t.Fatalf("newExec from inline credentials: %v", err)
		}
	}

	if _, err := ManagedProviderConfig(ManagedConfig{Name: "bad", Kind: "unknown"}); err == nil || !strings.Contains(err.Error(), "unsupported provider kind") {
		t.Fatalf("unknown kind error = %v", err)
	}
	if _, err := ManagedProviderConfig(ManagedConfig{Name: "bad", Kind: "manual", Timeout: "-1s"}); err == nil {
		t.Fatal("negative timeout was accepted")
	}
}
