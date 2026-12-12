package dns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// acmednsProvider updates a delegated acme-dns account. The credentials file
// uses the JSON layout exported by acme-dns clients:
//
//	{"username":"...","password":"...","fulldomain":"abc.acme-dns.io",
//	 "subdomain":"abc","server_url":"https://auth.acme-dns.io"}
type acmednsProvider struct {
	serverURL  string
	username   string
	password   string
	subdomain  string
	fulldomain string
	client     *http.Client
}

type acmednsCredentials struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	Subdomain  string `json:"subdomain"`
	FullDomain string `json:"fulldomain"`
	ServerURL  string `json:"server_url"`
}

func newACMEDNS(cfg ProviderConfig) (DNSProvider, error) {
	var creds acmednsCredentials
	if err := loadJSONFile(cfg.CredentialsFile, &creds); err != nil {
		return nil, err
	}
	if creds.ServerURL == "" || creds.Username == "" || creds.Password == "" || creds.Subdomain == "" {
		return nil, fmt.Errorf("dns: acmedns provider %q: server_url, username, password, and subdomain are required", cfg.Name)
	}
	return &acmednsProvider{
		serverURL:  strings.TrimRight(creds.ServerURL, "/"),
		username:   creds.Username,
		password:   creds.Password,
		subdomain:  creds.Subdomain,
		fulldomain: strings.TrimSuffix(creds.FullDomain, "."),
		client:     &http.Client{Timeout: providerTimeout(cfg, 30*time.Second)},
	}, nil
}

func (p *acmednsProvider) Present(ctx context.Context, fqdn, value string) error {
	return p.update(ctx, value, fqdn)
}

func (p *acmednsProvider) CleanUp(ctx context.Context, fqdn, value string) error {
	// acme-dns has no delete operation; an empty TXT value removes the
	// challenge content.
	return p.update(context.WithoutCancel(ctx), "", fqdn)
}

func (p *acmednsProvider) CheckPropagation(ctx context.Context, fqdn, value string) error {
	name := p.fulldomain
	if name == "" {
		name = fqdn
	}
	return lookupTXT(ctx, name, value)
}

func (p *acmednsProvider) update(ctx context.Context, value, fqdn string) error {
	body, err := json.Marshal(map[string]string{"subdomain": p.subdomain, "txt": value})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.serverURL+"/update", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-User", p.username)
	req.Header.Set("X-Api-Key", p.password)
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("dns: acmedns update %s: %w", strings.TrimSuffix(fqdn, "."), err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("dns: acmedns update %s: %s: %s", strings.TrimSuffix(fqdn, "."), resp.Status, strings.TrimSpace(string(raw)))
	}
	return nil
}
