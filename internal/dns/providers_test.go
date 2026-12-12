package dns

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFactoryResolveExecProvider(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exec DNS provider fixture uses a POSIX shell script")
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "calls.log")
	script := filepath.Join(dir, "dns.sh")
	body := "#!/bin/sh\nprintf '%s|%s|%s\\n' \"$CERTWARDEN_DNS_ACTION\" \"$1\" \"$2\" >> " + logPath + "\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatalf("write script: %v", err)
	}
	creds, err := json.Marshal(execCredentials{Present: []string{script}, Cleanup: []string{script}})
	if err != nil {
		t.Fatalf("marshal creds: %v", err)
	}
	credsPath := filepath.Join(dir, "creds.json")
	if err := os.WriteFile(credsPath, creds, 0o600); err != nil {
		t.Fatalf("write creds: %v", err)
	}
	factory := NewFactory()
	if err := factory.Register(ProviderConfig{Name: "hook", Kind: ProviderExec, CredentialsFile: credsPath}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	provider, err := factory.Resolve(context.Background(), "hook")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := provider.Present(context.Background(), "_acme-challenge.example.com.", "value-1"); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if err := provider.CleanUp(context.Background(), "_acme-challenge.example.com.", "value-1"); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	got := strings.TrimSpace(string(raw))
	want := "present|_acme-challenge.example.com.|value-1\ncleanup|_acme-challenge.example.com.|value-1"
	if got != want {
		t.Fatalf("exec calls = %q, want %q", got, want)
	}
	if _, err := factory.Resolve(context.Background(), "missing"); err == nil {
		t.Fatal("unknown provider resolved")
	}
}

func TestCloudflareProviderLifecycle(t *testing.T) {
	var mu sync.Mutex
	var created, deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			http.Error(w, "missing token", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			writeCloudflareResult(w, []map[string]any{{"id": "zone-1", "name": "example.com"}})
		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone-1/dns_records":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			created = append(created, body["name"].(string)+"="+body["content"].(string))
			mu.Unlock()
			writeCloudflareResult(w, map[string]any{"id": "record-1"})
		case r.Method == http.MethodDelete && r.URL.Path == "/zones/zone-1/dns_records/record-1":
			mu.Lock()
			deleted = append(deleted, "record-1")
			mu.Unlock()
			writeCloudflareResult(w, map[string]any{"id": "record-1"})
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-1/dns_records":
			writeCloudflareResult(w, []map[string]any{})
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	creds := filepath.Join(dir, "cloudflare.env")
	if err := os.WriteFile(creds, []byte("CF_API_TOKEN=token\nCF_API_URL="+srv.URL+"\n"), 0o600); err != nil {
		t.Fatalf("write creds: %v", err)
	}
	provider, err := newCloudflare(ProviderConfig{Name: "cf", Kind: ProviderCloudflare, Zone: "example.com", CredentialsFile: creds, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("newCloudflare: %v", err)
	}
	if err := provider.Present(context.Background(), "_acme-challenge.example.com.", "txt-value"); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if err := provider.CleanUp(context.Background(), "_acme-challenge.example.com.", "txt-value"); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(created) != 1 || created[0] != "_acme-challenge.example.com=txt-value" {
		t.Fatalf("created = %v", created)
	}
	if len(deleted) != 1 || deleted[0] != "record-1" {
		t.Fatalf("deleted = %v", deleted)
	}
}

func writeCloudflareResult(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
}

func TestACMEDNSProviderUpdate(t *testing.T) {
	var mu sync.Mutex
	var updates []map[string]string
	var user, key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/update" || r.Method != http.MethodPost {
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		mu.Lock()
		user, key = r.Header.Get("X-Api-User"), r.Header.Get("X-Api-Key")
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		updates = append(updates, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	dir := t.TempDir()
	creds := filepath.Join(dir, "acmedns.json")
	doc, _ := json.Marshal(map[string]string{
		"username":   "user",
		"password":   "pass",
		"subdomain":  "sub",
		"fulldomain": "sub.acme-dns.io",
		"server_url": srv.URL,
	})
	if err := os.WriteFile(creds, doc, 0o600); err != nil {
		t.Fatalf("write creds: %v", err)
	}
	provider, err := newACMEDNS(ProviderConfig{Name: "adns", Kind: ProviderACMEDNS, CredentialsFile: creds})
	if err != nil {
		t.Fatalf("newACMEDNS: %v", err)
	}
	if err := provider.Present(context.Background(), "_acme-challenge.example.com.", "value-2"); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if err := provider.CleanUp(context.Background(), "_acme-challenge.example.com.", "value-2"); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if user != "user" || key != "pass" {
		t.Fatalf("auth headers = %q/%q", user, key)
	}
	if len(updates) != 2 || updates[0]["txt"] != "value-2" || updates[1]["txt"] != "" {
		t.Fatalf("updates = %v", updates)
	}
	if updates[0]["subdomain"] != "sub" {
		t.Fatalf("subdomain = %q", updates[0]["subdomain"])
	}
}

func TestManualProviderFailsFast(t *testing.T) {
	err := (&Manual{}).Present(context.Background(), "_acme-challenge.example.com.", "v")
	if err == nil || !strings.Contains(err.Error(), "_acme-challenge.example.com") {
		t.Fatalf("Manual.Present = %v, want operator instruction", err)
	}
}
