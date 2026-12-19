package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/model"
)

const dnsProviderColumns = `name, kind, config_enc, created_at, updated_at`

// UpsertDNSProvider inserts a provider or updates its kind, encrypted config,
// and updated_at while preserving the original created_at.
func (s *SQLiteStore) UpsertDNSProvider(ctx context.Context, p *model.DNSProvider) error {
	if s == nil || s.db == nil {
		return ErrClosed
	}
	if p == nil || strings.TrimSpace(p.Name) == "" {
		return invalidf("store: dns provider requires a name")
	}
	if strings.TrimSpace(p.Kind) == "" {
		return invalidf("store: dns provider %q requires a kind", p.Name)
	}
	if len(p.ConfigEnc) == 0 {
		return invalidf("store: dns provider %q requires encrypted config", p.Name)
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = p.CreatedAt
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO dns_providers
		(name, kind, config_enc, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			kind = excluded.kind,
			config_enc = excluded.config_enc,
			updated_at = excluded.updated_at`,
		p.Name, p.Kind, p.ConfigEnc, formatTime(p.CreatedAt), formatTime(p.UpdatedAt))
	return mapErr(err)
}

// GetDNSProvider loads one provider by name.
func (s *SQLiteStore) GetDNSProvider(ctx context.Context, name string) (*model.DNSProvider, error) {
	if s == nil || s.db == nil {
		return nil, ErrClosed
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+dnsProviderColumns+` FROM dns_providers WHERE name = ?`, name)
	provider, err := scanDNSProvider(row)
	if err != nil {
		return nil, mapErr(err)
	}
	return provider, nil
}

// ListDNSProviders lists providers ordered by name.
func (s *SQLiteStore) ListDNSProviders(ctx context.Context) ([]*model.DNSProvider, error) {
	if s == nil || s.db == nil {
		return nil, ErrClosed
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+dnsProviderColumns+` FROM dns_providers ORDER BY name`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*model.DNSProvider
	for rows.Next() {
		provider, err := scanDNSProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, provider)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDNSProvider(row rowScanner) (*model.DNSProvider, error) {
	var provider model.DNSProvider
	var createdAt, updatedAt string
	if err := row.Scan(&provider.Name, &provider.Kind, &provider.ConfigEnc, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	var err error
	if provider.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("store: parse dns provider created_at: %w", err)
	}
	if provider.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, fmt.Errorf("store: parse dns provider updated_at: %w", err)
	}
	return &provider, nil
}

const domainColumns = `name, zone, dns_provider, created_at, notes`

// UpsertDomain inserts a domain binding or updates its zone, provider, and
// notes while preserving created_at.
func (s *SQLiteStore) UpsertDomain(ctx context.Context, d *model.Domain) error {
	if s == nil || s.db == nil {
		return ErrClosed
	}
	if d == nil || strings.TrimSpace(d.Name) == "" {
		return invalidf("store: domain requires a name")
	}
	if strings.TrimSpace(d.Zone) == "" {
		return invalidf("store: domain %q requires a zone", d.Name)
	}
	if strings.TrimSpace(d.DNSProvider) == "" {
		return invalidf("store: domain %q requires a dns provider", d.Name)
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO domains
		(name, zone, dns_provider, created_at, notes)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			zone = excluded.zone,
			dns_provider = excluded.dns_provider,
			notes = excluded.notes`,
		d.Name, d.Zone, d.DNSProvider, formatTime(d.CreatedAt), d.Notes)
	return mapErr(err)
}

// GetDomain loads one domain binding by name.
func (s *SQLiteStore) GetDomain(ctx context.Context, name string) (*model.Domain, error) {
	if s == nil || s.db == nil {
		return nil, ErrClosed
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+domainColumns+` FROM domains WHERE name = ?`, name)
	domain, err := scanDomain(row)
	if err != nil {
		return nil, mapErr(err)
	}
	return domain, nil
}

// ListDomains lists domain bindings ordered by name.
func (s *SQLiteStore) ListDomains(ctx context.Context) ([]*model.Domain, error) {
	if s == nil || s.db == nil {
		return nil, ErrClosed
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+domainColumns+` FROM domains ORDER BY name`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []*model.Domain
	for rows.Next() {
		domain, err := scanDomain(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, domain)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

func scanDomain(row rowScanner) (*model.Domain, error) {
	var domain model.Domain
	var createdAt string
	if err := row.Scan(&domain.Name, &domain.Zone, &domain.DNSProvider, &createdAt, &domain.Notes); err != nil {
		return nil, err
	}
	var err error
	if domain.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, fmt.Errorf("store: parse domain created_at: %w", err)
	}
	return &domain, nil
}
