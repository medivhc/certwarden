package dns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const defaultCloudflareAPI = "https://api.cloudflare.com/client/v4"

// cloudflareProvider manages TXT records through the Cloudflare API.
//
// The credentials file is a shell-style KEY=VALUE file. Either a scoped API
// token (CF_API_TOKEN) or the legacy global key (CF_API_EMAIL + CF_API_KEY) is
// accepted. CF_API_URL overrides the API base for tests.
type cloudflareProvider struct {
	api   string
	zone  string
	token string
	email string
	key   string
	ttl   int

	client *http.Client

	mu      sync.Mutex
	records map[string]string // fqdn\x00value -> record id
}

type cloudflareEnvelope struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result json.RawMessage `json:"result"`
}

type cloudflareZone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type cloudflareRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

func newCloudflare(cfg ProviderConfig) (DNSProvider, error) {
	values, err := loadEnvFile(cfg.CredentialsFile)
	if err != nil {
		return nil, err
	}
	token := firstNonEmpty(values["CF_API_TOKEN"], values["CLOUDFLARE_API_TOKEN"])
	email := firstNonEmpty(values["CF_API_EMAIL"], values["CLOUDFLARE_EMAIL"])
	key := firstNonEmpty(values["CF_API_KEY"], values["CLOUDFLARE_API_KEY"])
	if token == "" && (email == "" || key == "") {
		return nil, fmt.Errorf("dns: cloudflare provider %q: set CF_API_TOKEN or CF_API_EMAIL+CF_API_KEY", cfg.Name)
	}
	if strings.TrimSpace(cfg.Zone) == "" {
		return nil, fmt.Errorf("dns: cloudflare provider %q: zone is required", cfg.Name)
	}
	api := firstNonEmpty(values["CF_API_URL"], defaultCloudflareAPI)
	return &cloudflareProvider{
		api:     strings.TrimRight(api, "/"),
		zone:    strings.TrimSuffix(strings.TrimSpace(cfg.Zone), "."),
		token:   token,
		email:   email,
		key:     key,
		ttl:     60,
		client:  &http.Client{Timeout: providerTimeout(cfg, 30*time.Second)},
		records: make(map[string]string),
	}, nil
}

func (p *cloudflareProvider) Present(ctx context.Context, fqdn, value string) error {
	zoneID, err := p.zoneID(ctx)
	if err != nil {
		return err
	}
	name := strings.TrimSuffix(fqdn, ".")
	body := map[string]any{
		"type":    "TXT",
		"name":    name,
		"content": value,
		"ttl":     p.ttl,
	}
	var record cloudflareRecord
	if err := p.do(ctx, http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records", body, &record); err != nil {
		return fmt.Errorf("dns: cloudflare present %s: %w", name, err)
	}
	p.mu.Lock()
	p.records[name+"\x00"+value] = record.ID
	p.mu.Unlock()
	return nil
}

func (p *cloudflareProvider) CleanUp(ctx context.Context, fqdn, value string) error {
	name := strings.TrimSuffix(fqdn, ".")
	key := name + "\x00" + value
	p.mu.Lock()
	id := p.records[key]
	p.mu.Unlock()
	zoneID, err := p.zoneID(ctx)
	if err != nil {
		return err
	}
	if id != "" {
		if err := p.do(ctx, http.MethodDelete, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(id), nil, nil); err != nil {
			return fmt.Errorf("dns: cloudflare cleanup %s: %w", name, err)
		}
		p.mu.Lock()
		delete(p.records, key)
		p.mu.Unlock()
		return nil
	}
	// A restart or partial failure loses the in-memory id. Look the record up
	// by name and content so cleanup remains best-effort.
	var records []cloudflareRecord
	query := url.Values{"type": {"TXT"}, "name": {name}, "content": {value}}
	if err := p.do(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID)+"/dns_records?"+query.Encode(), nil, &records); err != nil {
		return fmt.Errorf("dns: cloudflare list %s: %w", name, err)
	}
	for _, record := range records {
		if record.Content != value {
			continue
		}
		if err := p.do(ctx, http.MethodDelete, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(record.ID), nil, nil); err != nil {
			return fmt.Errorf("dns: cloudflare cleanup %s: %w", name, err)
		}
	}
	return nil
}

func (p *cloudflareProvider) CheckPropagation(ctx context.Context, fqdn, value string) error {
	return lookupTXT(ctx, fqdn, value)
}

func (p *cloudflareProvider) zoneID(ctx context.Context) (string, error) {
	query := url.Values{"name": {p.zone}}
	var zones []cloudflareZone
	if err := p.do(ctx, http.MethodGet, "/zones?"+query.Encode(), nil, &zones); err != nil {
		return "", err
	}
	if len(zones) == 0 {
		return "", fmt.Errorf("dns: cloudflare zone %q not found", p.zone)
	}
	return zones[0].ID, nil
}

func (p *cloudflareProvider) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.api+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	} else {
		req.Header.Set("X-Auth-Email", p.email)
		req.Header.Set("X-Auth-Key", p.key)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var envelope cloudflareEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("dns: cloudflare decode response (%s): %w", resp.Status, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !envelope.Success {
		messages := make([]string, 0, len(envelope.Errors))
		for _, item := range envelope.Errors {
			messages = append(messages, fmt.Sprintf("%d: %s", item.Code, item.Message))
		}
		if len(messages) == 0 {
			messages = append(messages, resp.Status)
		}
		return fmt.Errorf("dns: cloudflare API: %s", strings.Join(messages, "; "))
	}
	if out != nil && len(envelope.Result) > 0 {
		if err := json.Unmarshal(envelope.Result, out); err != nil {
			return fmt.Errorf("dns: cloudflare decode result: %w", err)
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
