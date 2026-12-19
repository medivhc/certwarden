package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/backup"
	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/orders"
	"github.com/medivhc/certwarden/internal/recovery"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// OrderManager is the subset of the ACME order worker used by the admin API.
type OrderManager interface {
	Create(ctx context.Context, req orders.CreateRequest) (*model.Order, error)
	ContinueManual(ctx context.Context, orderID string) error
	Cancel(ctx context.Context, orderID string) error
}

// RenewalManager is the subset of the renewal scheduler used by the admin API.
type RenewalManager interface {
	Schedule(ctx context.Context, certID string, trigger model.RenewalTrigger, at time.Time) (*model.Renewal, error)
}

// CertificateRevoker is the ACME revocation boundary.
type CertificateRevoker interface {
	Revoke(ctx context.Context, cert *model.Certificate, reason acme.RevocationReason) error
}

// DashboardPublisher rebuilds and publishes the static dashboard.
type DashboardPublisher interface {
	Publish(ctx context.Context) (*protocol.Snapshot, error)
}

// AdminAPI is served only on the Unix socket. It is never bound to a network
// address.
type AdminAPI struct {
	Store     store.Store
	Tokens    EnrollmentTokenIssuer
	EnrollTTL time.Duration
	Version   string
	Started   time.Time
	Now       func() time.Time
	Orders    OrderManager
	Renewals  RenewalManager
	Issuer    CertificateRevoker
	Dashboard DashboardPublisher
	// DataDir, BackupDir, and MasterKey wire the DB-managed control plane:
	// provider configs are encrypted with MasterKey, backups snapshot DataDir
	// into BackupDir, and verify defaults to DataDir when no dir is supplied.
	DataDir    string
	BackupDir  string
	MasterKey  *cryptox.MasterKey
	DNSFactory *dns.Factory
}

// EnrollmentTokenIssuer mints one-time enrollment tokens.
type EnrollmentTokenIssuer interface {
	NewOpaqueToken(agentID, kind, familyID string, ttl time.Duration) (string, []byte, error)
}

// NewAdminAPI constructs the administrative handler set.
func NewAdminAPI(s store.Store) *AdminAPI {
	return &AdminAPI{Store: s, EnrollTTL: 24 * time.Hour, Started: time.Now(), Now: time.Now}
}

// SetTokens wires the token issuer used by agent creation.
func (a *AdminAPI) SetTokens(tokens EnrollmentTokenIssuer, enrollTTL time.Duration) {
	if a == nil {
		return
	}
	a.Tokens = tokens
	if enrollTTL > 0 {
		a.EnrollTTL = enrollTTL
	}
}

// Routes returns the admin API mux.
func (a *AdminAPI) Routes() http.Handler {
	return tracing.Middleware(newMux(a.adminRouteTable()))
}

type adminStatus struct {
	Version       string    `json:"version"`
	Time          time.Time `json:"time"`
	UptimeSeconds int64     `json:"uptime_seconds"`
	Agents        int       `json:"agents"`
	Certificates  int       `json:"certificates"`
}

// adminAgent is one row of AgentList. Keeping the response a named type lets
// the OpenAPI schema test compare the published properties against the Go wire
// type instead of a map literal.
type adminAgent struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Status              string     `json:"status"`
	Version             string     `json:"version"`
	CreatedAt           time.Time  `json:"created_at"`
	LastSeenAt          *time.Time `json:"last_seen_at,omitempty"`
	EncryptionPublicKey string     `json:"encryption_public_key,omitempty"`
	Grants              []string   `json:"grants"`
}

type agentList struct {
	Agents []adminAgent `json:"agents"`
}

type auditList struct {
	Entries []*model.AuditEntry `json:"entries"`
	Count   int                 `json:"count"`
}

// Status implements GET /v1/admin/status.
func (a *AdminAPI) Status(w http.ResponseWriter, r *http.Request) {
	now := a.now()
	agents, err := a.Store.ListAgents(r.Context())
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	certs, err := a.Store.ListCertificates(r.Context())
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	started := a.Started
	if started.IsZero() {
		started = now
	}
	writeJSON(w, http.StatusOK, adminStatus{
		Version:       a.Version,
		Time:          now.UTC(),
		UptimeSeconds: int64(now.Sub(started).Seconds()),
		Agents:        len(agents),
		Certificates:  len(certs),
	})
}

// ListAgents implements GET /v1/admin/agents.
func (a *AdminAPI) ListAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := a.Store.ListAgents(r.Context())
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	out := make([]adminAgent, 0, len(agents))
	for _, agent := range agents {
		grants, err := a.Store.ListGrants(r.Context(), agent.ID)
		if err != nil {
			writeServiceError(w, r, err)
			return
		}
		out = append(out, adminAgent{
			ID:                  agent.ID,
			Name:                agent.Name,
			Status:              string(agent.Status),
			Version:             agent.Version,
			CreatedAt:           agent.CreatedAt.UTC(),
			LastSeenAt:          agent.LastSeenAt,
			EncryptionPublicKey: agent.EncryptionPublicKey,
			Grants:              nonNilStrings(grants),
		})
	}
	writeJSON(w, http.StatusOK, agentList{Agents: out})
}

// ListAudit implements GET /v1/admin/audit. Times are RFC3339 timestamps;
// since is inclusive and until is exclusive.
func (a *AdminAPI) ListAudit(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "store is not configured")
		return
	}
	query := r.URL.Query()
	filter := store.AuditFilter{
		Actor:  strings.TrimSpace(query.Get("actor")),
		Action: strings.TrimSpace(query.Get("action")),
		Target: strings.TrimSpace(query.Get("target")),
	}
	var err error
	if raw := strings.TrimSpace(query.Get("since")); raw != "" {
		if filter.Since, err = parseAuditQueryTime(raw); err != nil {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "since must be an RFC3339 timestamp")
			return
		}
	}
	if raw := strings.TrimSpace(query.Get("until")); raw != "" {
		if filter.Until, err = parseAuditQueryTime(raw); err != nil {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "until must be an RFC3339 timestamp")
			return
		}
	}
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		limit, convErr := strconv.Atoi(raw)
		if convErr != nil || limit < 1 || limit > 1000 {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "limit must be between 1 and 1000")
			return
		}
		filter.Limit = limit
	}
	entries, err := a.Store.ListAudit(r.Context(), filter)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if entries == nil {
		// AuditList.entries is an array in docs/openapi.yaml; a nil slice would
		// serialize as null and break clients that expect a stable JSON shape.
		entries = []*model.AuditEntry{}
	}
	writeJSON(w, http.StatusOK, auditList{Entries: entries, Count: len(entries)})
}

func parseAuditQueryTime(raw string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, errors.New("invalid audit timestamp")
}

// audit appends a best-effort audit entry. A failed audit write must not undo a
// completed administrative action, but it is logged so operators can notice a
// broken database before compliance review.
func (a *AdminAPI) audit(r *http.Request, action, target string, detail map[string]any) {
	if a == nil || a.Store == nil || strings.TrimSpace(action) == "" {
		return
	}
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	actor := "admin"
	requestID := ""
	if r != nil {
		if value := strings.TrimSpace(r.Header.Get("X-Admin-Actor")); value != "" {
			actor = value
		}
		requestID = strings.TrimSpace(r.Header.Get("X-Request-ID"))
	}
	payload := "{}"
	if len(detail) > 0 {
		if raw, err := json.Marshal(detail); err == nil {
			payload = string(raw)
		}
	}
	entry := &model.AuditEntry{
		At:         a.now().UTC(),
		Actor:      actor,
		Action:     action,
		Target:     target,
		DetailJSON: payload,
		RequestID:  requestID,
	}
	if err := a.Store.RecordAudit(ctx, entry); err != nil {
		slog.Warn("admin audit write failed", "action", action, "target", target, "error", err)
	}
}

type createAgentRequest struct {
	Name    string   `json:"name"`
	Grants  []string `json:"grants"`
	Version string   `json:"version"`
}

type createAgentResponse struct {
	AgentID         string    `json:"agent_id"`
	Name            string    `json:"name"`
	EnrollToken     string    `json:"enroll_token"`
	EnrollExpiresAt time.Time `json:"enroll_expires_at"`
	Grants          []string  `json:"grants"`
}

// CreateAgent implements POST /v1/admin/agents.
func (a *AdminAPI) CreateAgent(w http.ResponseWriter, r *http.Request) {
	if a.Tokens == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "token issuer is not configured")
		return
	}
	var req createAgentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "name is required")
		return
	}
	now := a.now().UTC()
	agent := &model.Agent{
		ID:        adminID("agt_"),
		Name:      req.Name,
		Status:    model.AgentActive,
		Version:   strings.TrimSpace(req.Version),
		CreatedAt: now,
	}
	if err := a.Store.CreateAgent(r.Context(), agent); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, r, http.StatusConflict, protocol.CodeConflict, "agent name already exists")
			return
		}
		writeServiceError(w, r, err)
		return
	}
	if err := a.Store.ReplaceGrants(r.Context(), agent.ID, cleanPatterns(req.Grants), "admin", now); err != nil {
		writeServiceError(w, r, err)
		return
	}
	familyID := adminID("fam_")
	plain, hash, err := a.Tokens.NewOpaqueToken(agent.ID, string(model.TokenEnroll), familyID, a.EnrollTTL)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	expires := now.Add(a.EnrollTTL)
	if err := a.Store.CreateToken(r.Context(), &model.AgentToken{
		ID:        adminID("tok_"),
		AgentID:   agent.ID,
		Kind:      model.TokenEnroll,
		FamilyID:  familyID,
		TokenHash: hash,
		ExpiresAt: expires,
		CreatedAt: now,
	}); err != nil {
		writeServiceError(w, r, err)
		return
	}
	grants, err := a.Store.ListGrants(r.Context(), agent.ID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	a.audit(r, "agent.create", agent.ID, map[string]any{"name": agent.Name, "grants": grants})
	writeJSON(w, http.StatusCreated, createAgentResponse{
		AgentID:         agent.ID,
		Name:            agent.Name,
		EnrollToken:     plain,
		EnrollExpiresAt: expires,
		Grants:          nonNilStrings(grants),
	})
}

type grantsRequest struct {
	Grants []string `json:"grants"`
}

type grantsResponse struct {
	AgentID string   `json:"agent_id"`
	Grants  []string `json:"grants"`
}

// ReplaceGrants implements POST /v1/admin/agents/{id}/grants.
func (a *AdminAPI) ReplaceGrants(w http.ResponseWriter, r *http.Request) {
	var req grantsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	agentID := r.PathValue("id")
	if err := a.Store.ReplaceGrants(r.Context(), agentID, cleanPatterns(req.Grants), "admin", a.now().UTC()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, protocol.CodeNotFound, "agent not found")
			return
		}
		writeServiceError(w, r, err)
		return
	}
	grants, err := a.Store.ListGrants(r.Context(), agentID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	a.audit(r, "agent.grants", agentID, map[string]any{"grants": grants})
	writeJSON(w, http.StatusOK, grantsResponse{AgentID: agentID, Grants: nonNilStrings(grants)})
}

// RevokeAgent implements POST /v1/admin/agents/{id}/revoke.
func (a *AdminAPI) RevokeAgent(w http.ResponseWriter, r *http.Request) {
	agentID := r.PathValue("id")
	if err := a.Store.RevokeAgent(r.Context(), agentID, a.now().UTC()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, protocol.CodeNotFound, "agent not found")
			return
		}
		writeServiceError(w, r, err)
		return
	}
	a.audit(r, "agent.revoke", agentID, nil)
	w.WriteHeader(http.StatusNoContent)
}

// addProviderRequest is the wire contract for POST /v1/admin/providers.
type addProviderRequest dns.ManagedConfig

// dnsProviderResponse deliberately omits credential material; only metadata
// and non-secret routing fields are returned.
type dnsProviderResponse struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Zone      string    `json:"zone"`
	Timeout   string    `json:"timeout"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func normalizeProviderName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("name is required")
	}
	if len(name) > 64 {
		return "", errors.New("name is too long")
	}
	for i, ch := range name {
		alnum := ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
		if i == 0 && !alnum {
			return "", errors.New("name must start with a letter or digit")
		}
		if !alnum && ch != '.' && ch != '_' && ch != '-' {
			return "", errors.New("name contains unsupported characters")
		}
	}
	return name, nil
}

// AddDNSProvider implements POST /v1/admin/providers. It validates the
// provider configuration, encrypts it with the master key, upserts the row,
// and refreshes the live DNS factory when one is wired.
func (a *AdminAPI) AddDNSProvider(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "store is not configured")
		return
	}
	if a.MasterKey == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "master key is not configured")
		return
	}
	var req addProviderRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	cfg := dns.ManagedConfig(req)
	name, err := normalizeProviderName(cfg.Name)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	kind := dns.ProviderKind(strings.ToLower(strings.TrimSpace(cfg.Kind)))
	validKind := false
	for _, candidate := range dns.ProviderKinds {
		if kind == candidate {
			validKind = true
			break
		}
	}
	if !validKind {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "kind must be one of manual, cloudflare, rfc2136, acmedns, exec")
		return
	}
	cfg.Name = name
	cfg.Kind = string(kind)
	cfg.Zone = strings.TrimSpace(cfg.Zone)
	cfg.Timeout = strings.TrimSpace(cfg.Timeout)
	providerCfg, err := dns.ManagedProviderConfig(cfg)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	// Constructing the provider validates provider-specific credentials and
	// options before anything is encrypted or persisted.
	if _, err := dns.NewFactory().NewProvider(r.Context(), providerCfg); err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	plain, err := json.Marshal(cfg)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "encode provider configuration failed")
		return
	}
	encrypted, err := a.MasterKey.EncryptConfig(cfg.Name, cfg.Kind, plain)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "encrypt provider configuration failed")
		return
	}
	existing, err := a.Store.GetDNSProvider(r.Context(), cfg.Name)
	created := false
	switch {
	case err == nil:
	case errors.Is(err, store.ErrNotFound):
		created = true
		existing = nil
	default:
		writeServiceError(w, r, err)
		return
	}
	now := a.now().UTC()
	provider := &model.DNSProvider{
		Name:      cfg.Name,
		Kind:      cfg.Kind,
		ConfigEnc: encrypted,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if existing != nil {
		provider.CreatedAt = existing.CreatedAt
	}
	if err := a.Store.UpsertDNSProvider(r.Context(), provider); err != nil {
		if errors.Is(err, store.ErrInvalid) {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
			return
		}
		writeServiceError(w, r, err)
		return
	}
	if a.DNSFactory != nil {
		if err := a.DNSFactory.Register(providerCfg); err != nil {
			writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "register DNS provider failed")
			return
		}
	}
	a.audit(r, "provider.upsert", cfg.Name, map[string]any{
		"kind":    cfg.Kind,
		"zone":    cfg.Zone,
		"created": created,
	})
	writeJSON(w, http.StatusOK, dnsProviderResponse{
		Name:      cfg.Name,
		Kind:      cfg.Kind,
		Zone:      cfg.Zone,
		Timeout:   cfg.Timeout,
		CreatedAt: provider.CreatedAt,
		UpdatedAt: provider.UpdatedAt,
	})
}

type addDomainRequest struct {
	Name        string `json:"name"`
	Zone        string `json:"zone"`
	DNSProvider string `json:"dns_provider"`
	Notes       string `json:"notes"`
}

type domainResponse struct {
	Name        string    `json:"name"`
	Zone        string    `json:"zone"`
	DNSProvider string    `json:"dns_provider"`
	Notes       string    `json:"notes"`
	CreatedAt   time.Time `json:"created_at"`
}

// AddDomain implements POST /v1/admin/domains. The domain must resolve inside
// the supplied zone (defaulting to the normalized name) and reference an
// already-configured DNS provider.
func (a *AdminAPI) AddDomain(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "store is not configured")
		return
	}
	var req addDomainRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	names, err := certutil.NormalizeNames([]string{req.Name})
	if err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	name := names[0]
	zone := strings.TrimSpace(req.Zone)
	if zone == "" {
		zone = name
	}
	zones, err := certutil.NormalizeNames([]string{zone})
	if err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "invalid zone: "+err.Error())
		return
	}
	zone = zones[0]
	if strings.HasPrefix(zone, "*.") {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "zone must not be a wildcard")
		return
	}
	if name != zone && !strings.HasSuffix(name, "."+zone) {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "name must be inside zone")
		return
	}
	provider := strings.TrimSpace(req.DNSProvider)
	if provider == "" {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "dns_provider is required")
		return
	}
	if len(provider) > 64 {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "dns_provider is too long")
		return
	}
	notes := strings.TrimSpace(req.Notes)
	if len(notes) > 1024 {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "notes is too long")
		return
	}
	if _, err := a.Store.GetDNSProvider(r.Context(), provider); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "dns_provider is not configured")
			return
		}
		writeServiceError(w, r, err)
		return
	}
	existing, err := a.Store.GetDomain(r.Context(), name)
	created := false
	switch {
	case err == nil:
	case errors.Is(err, store.ErrNotFound):
		created = true
		existing = nil
	default:
		writeServiceError(w, r, err)
		return
	}
	now := a.now().UTC()
	domain := &model.Domain{
		Name:        name,
		Zone:        zone,
		DNSProvider: provider,
		CreatedAt:   now,
		Notes:       notes,
	}
	if existing != nil {
		domain.CreatedAt = existing.CreatedAt
	}
	if err := a.Store.UpsertDomain(r.Context(), domain); err != nil {
		if errors.Is(err, store.ErrInvalid) {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
			return
		}
		writeServiceError(w, r, err)
		return
	}
	a.audit(r, "domain.upsert", name, map[string]any{
		"zone":         zone,
		"dns_provider": provider,
		"created":      created,
	})
	writeJSON(w, http.StatusOK, domainResponse{
		Name:        name,
		Zone:        zone,
		DNSProvider: provider,
		Notes:       notes,
		CreatedAt:   domain.CreatedAt,
	})
}

// dnsProviderList is the GET /v1/admin/providers envelope. Entries use the
// same credential-free DTO as the write endpoint.
type dnsProviderList struct {
	Providers []dnsProviderResponse `json:"providers"`
}

// ListDNSProviders implements GET /v1/admin/providers. Stored configs are
// decrypted only to recover the non-secret zone/timeout metadata; credentials
// never leave the server.
func (a *AdminAPI) ListDNSProviders(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "store is not configured")
		return
	}
	if a.MasterKey == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "master key is not configured")
		return
	}
	providers, err := a.Store.ListDNSProviders(r.Context())
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	out := make([]dnsProviderResponse, 0, len(providers))
	for _, provider := range providers {
		plain, err := a.MasterKey.DecryptConfig(provider.Name, provider.Kind, provider.ConfigEnc)
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "decrypt dns provider configuration failed")
			return
		}
		var cfg dns.ManagedConfig
		if err := json.Unmarshal(plain, &cfg); err != nil {
			writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "decode dns provider configuration failed")
			return
		}
		out = append(out, dnsProviderResponse{
			Name:      provider.Name,
			Kind:      provider.Kind,
			Zone:      cfg.Zone,
			Timeout:   cfg.Timeout,
			CreatedAt: provider.CreatedAt,
			UpdatedAt: provider.UpdatedAt,
		})
	}
	writeJSON(w, http.StatusOK, dnsProviderList{Providers: out})
}

type domainList struct {
	Domains []domainResponse `json:"domains"`
}

// ListDomains implements GET /v1/admin/domains.
func (a *AdminAPI) ListDomains(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "store is not configured")
		return
	}
	domains, err := a.Store.ListDomains(r.Context())
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	out := make([]domainResponse, 0, len(domains))
	for _, domain := range domains {
		out = append(out, domainResponse{
			Name:        domain.Name,
			Zone:        domain.Zone,
			DNSProvider: domain.DNSProvider,
			Notes:       domain.Notes,
			CreatedAt:   domain.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, domainList{Domains: out})
}

// challengeTypes are the challenge types the admin API accepts and publishes.
// tls-alpn-01 exists in the agent protocol but is not created through this API.
var challengeTypes = []protocol.ChallengeType{
	protocol.ChallengeDNS01,
	protocol.ChallengeHTTP01,
}

// parseChallengeType validates an operator-provided challenge name. The empty
// string keeps the historical dns-01 default.
func parseChallengeType(raw string) (protocol.ChallengeType, bool) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return protocol.ChallengeDNS01, true
	}
	for _, candidate := range challengeTypes {
		if raw == string(candidate) {
			return candidate, true
		}
	}
	return "", false
}

// parseOrderTrigger validates an operator-provided trigger. The empty string
// keeps the historical manual default.
func parseOrderTrigger(raw string) (model.OrderTrigger, bool) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return model.OrderTriggerManual, true
	}
	for _, candidate := range model.OrderTriggers {
		if raw == string(candidate) {
			return candidate, true
		}
	}
	return "", false
}

type createOrderRequest struct {
	Names          []string `json:"names"`
	Domains        []string `json:"domains"`
	Challenge      string   `json:"challenge"`
	DNSProvider    string   `json:"dns_provider"`
	AccountID      string   `json:"account_id"`
	Trigger        string   `json:"trigger"`
	IdempotencyKey string   `json:"idempotency_key"`
}

type orderAccepted struct {
	OrderID       string                 `json:"order_id"`
	Status        model.OrderStatus      `json:"status"`
	Names         []string               `json:"names"`
	ChallengeType protocol.ChallengeType `json:"challenge_type"`
	Trigger       model.OrderTrigger     `json:"trigger"`
}

// CreateOrder implements POST /v1/admin/orders.
func (a *AdminAPI) CreateOrder(w http.ResponseWriter, r *http.Request) {
	if a.Orders == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "ACME order worker is not configured; set acme.cas in server.yaml and restart serve")
		return
	}
	var req createOrderRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	names := req.Names
	if len(names) == 0 {
		names = req.Domains
	}
	accountID := strings.TrimSpace(req.AccountID)
	if len(accountID) > 128 {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "account_id is too long")
		return
	}
	provider := strings.TrimSpace(req.DNSProvider)
	if len(provider) > 128 {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "dns_provider is too long")
		return
	}
	idempotencyKey := strings.TrimSpace(req.IdempotencyKey)
	if len(idempotencyKey) > 200 {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "idempotency_key is too long")
		return
	}
	challenge, ok := parseChallengeType(req.Challenge)
	if !ok {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "challenge must be dns-01 or http-01")
		return
	}
	trigger, ok := parseOrderTrigger(req.Trigger)
	if !ok {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "unsupported trigger")
		return
	}
	order, err := a.Orders.Create(r.Context(), orders.CreateRequest{
		AccountID:      accountID,
		Names:          names,
		ChallengeType:  challenge,
		DNSProvider:    provider,
		Trigger:        trigger,
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrConflict):
			writeError(w, r, http.StatusConflict, protocol.CodeConflict, err.Error())
		case errors.Is(err, orders.ErrInvalidOrder):
			// Validation failures are operator-facing; anything else could
			// carry SQL or filesystem details, so it stays in the server log
			// and the client only sees a generic error.
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		case isUpstreamUnavailable(err):
			writeServiceError(w, r, err)
		default:
			writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "order creation failed")
		}
		return
	}
	a.audit(r, "order.create", order.ID, map[string]any{
		"names":          order.Domains,
		"challenge_type": order.ChallengeType,
		"trigger":        order.Trigger,
	})
	writeJSON(w, http.StatusAccepted, orderAccepted{
		OrderID:       order.ID,
		Status:        order.Status,
		Names:         nonNilStrings(order.Domains),
		ChallengeType: order.ChallengeType,
		Trigger:       order.Trigger,
	})
}

type continueOrderRequest struct {
	Cancel bool `json:"cancel"`
}

// ContinueOrder implements POST /v1/admin/orders/{id}/continue.
func (a *AdminAPI) ContinueOrder(w http.ResponseWriter, r *http.Request) {
	if a.Orders == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "ACME order worker is not configured; set acme.cas in server.yaml and restart serve")
		return
	}
	var req continueOrderRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
			return
		}
	}
	id := r.PathValue("id")
	var err error
	if req.Cancel {
		err = a.Orders.Cancel(r.Context(), id)
	} else {
		err = a.Orders.ContinueManual(r.Context(), id)
	}
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, r, http.StatusConflict, protocol.CodeConflict, "order not found")
		case errors.Is(err, orders.ErrInvalidOrder):
			writeError(w, r, http.StatusConflict, protocol.CodeConflict, err.Error())
		case isUpstreamUnavailable(err):
			writeServiceError(w, r, err)
		default:
			writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "order update failed")
		}
		return
	}
	action := "order.continue"
	if req.Cancel {
		action = "order.cancel"
	}
	a.audit(r, action, id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// RenewCertificate implements POST /v1/admin/certificates/{id}/renew.
func (a *AdminAPI) RenewCertificate(w http.ResponseWriter, r *http.Request) {
	if a.Renewals == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "renewal scheduler is not configured; set acme.cas in server.yaml and restart serve")
		return
	}
	id := r.PathValue("id")
	renewal, err := a.Renewals.Schedule(r.Context(), id, model.RenewalTriggerManual, a.now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, protocol.CodeNotFound, "certificate not found")
			return
		}
		if isUpstreamUnavailable(err) {
			writeServiceError(w, r, err)
			return
		}
		writeError(w, r, http.StatusConflict, protocol.CodeConflict, err.Error())
		return
	}
	a.audit(r, "certificate.renew", id, map[string]any{"renewal_id": renewal.ID, "trigger": renewal.Trigger})
	writeJSON(w, http.StatusAccepted, renewAccepted{
		RenewalID:     renewal.ID,
		CertificateID: renewal.CertificateID,
		Status:        renewal.Status,
		ScheduledAt:   renewal.ScheduledAt,
	})
}

type renewAccepted struct {
	RenewalID     string              `json:"renewal_id"`
	CertificateID string              `json:"certificate_id"`
	Status        model.RenewalStatus `json:"status"`
	ScheduledAt   time.Time           `json:"scheduled_at"`
}

type revokeCertificateRequest struct {
	Reason int `json:"reason"`
}

// RevokeCertificate implements POST /v1/admin/certificates/{id}/revoke.
func (a *AdminAPI) RevokeCertificate(w http.ResponseWriter, r *http.Request) {
	if a.Issuer == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "ACME issuer is not configured; set acme.cas in server.yaml and restart serve")
		return
	}
	var req revokeCertificateRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
			return
		}
	}
	cert, err := a.Store.GetCertificate(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, protocol.CodeNotFound, "certificate not found")
			return
		}
		writeServiceError(w, r, err)
		return
	}
	if err := a.Issuer.Revoke(r.Context(), cert, acme.RevocationReason(req.Reason)); err != nil {
		if isUpstreamUnavailable(err) {
			writeServiceError(w, r, err)
			return
		}
		writeError(w, r, http.StatusBadGateway, protocol.CodeBadRequest, err.Error())
		return
	}
	now := a.now().UTC()
	if err := a.Store.SetCertificateStatus(r.Context(), cert.ID, model.CertificateRevoked, &now); err != nil {
		writeServiceError(w, r, err)
		return
	}
	a.audit(r, "certificate.revoke", cert.ID, map[string]any{"reason": int(req.Reason)})
	w.WriteHeader(http.StatusNoContent)
}

// adminOrder is the full order projection returned by GET
// /v1/admin/orders/{id}. Optional diagnostic fields are always present so
// scripts can rely on a stable object shape.
type adminOrder struct {
	ID             string                 `json:"id"`
	AccountID      string                 `json:"account_id"`
	Names          []string               `json:"names"`
	ChallengeType  protocol.ChallengeType `json:"challenge_type"`
	Status         model.OrderStatus      `json:"status"`
	Error          string                 `json:"error"`
	Attempts       int                    `json:"attempts"`
	IdempotencyKey string                 `json:"idempotency_key"`
	Trigger        model.OrderTrigger     `json:"trigger"`
	CreatedAt      time.Time              `json:"created_at"`
	UpdatedAt      time.Time              `json:"updated_at"`
}

// GetOrder implements GET /v1/admin/orders/{id}.
func (a *AdminAPI) GetOrder(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "store is not configured")
		return
	}
	order, err := a.Store.GetOrder(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, protocol.CodeNotFound, "order not found")
			return
		}
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, adminOrder{
		ID:             order.ID,
		AccountID:      order.AccountID,
		Names:          nonNilStrings(order.Domains),
		ChallengeType:  order.ChallengeType,
		Status:         order.Status,
		Error:          order.Error,
		Attempts:       order.Attempts,
		IdempotencyKey: order.IdempotencyKey,
		Trigger:        order.Trigger,
		CreatedAt:      order.CreatedAt,
		UpdatedAt:      order.UpdatedAt,
	})
}

// adminCertificate is one row of GET /v1/admin/certificates. The logical
// certificate record is metadata only; PEM material and private keys stay out
// of the admin response.
type adminCertificate struct {
	ID                string                  `json:"id"`
	PrimaryDomain     string                  `json:"primary_domain"`
	KeyType           protocol.KeyType        `json:"key_type"`
	Issuer            string                  `json:"issuer"`
	Serial            string                  `json:"serial"`
	FingerprintSHA256 string                  `json:"fingerprint_sha256"`
	NotBefore         time.Time               `json:"not_before"`
	NotAfter          time.Time               `json:"not_after"`
	Status            model.CertificateStatus `json:"status"`
	CurrentVersion    int                     `json:"current_version"`
	OrderID           string                  `json:"order_id"`
	CreatedAt         time.Time               `json:"created_at"`
	UpdatedAt         time.Time               `json:"updated_at"`
	RevokedAt         *time.Time              `json:"revoked_at,omitempty"`
}

type adminCertificateList struct {
	Certificates []adminCertificate `json:"certificates"`
}

// parseExpiringWindow parses --expiring / ?expiring= filters. It accepts Go
// durations plus a day suffix such as 30d.
func parseExpiringWindow(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasSuffix(raw, "d") {
		days, err := strconv.ParseFloat(strings.TrimSuffix(raw, "d"), 64)
		if err != nil || math.IsNaN(days) || math.IsInf(days, 0) || days <= 0 ||
			days > float64(math.MaxInt64)/float64(24*time.Hour) {
			return 0, errors.New("expiring window must be a positive duration")
		}
		return time.Duration(days * float64(24*time.Hour)), nil
	}
	window, err := time.ParseDuration(raw)
	if err != nil || window <= 0 {
		return 0, errors.New("expiring window must be a positive duration")
	}
	return window, nil
}

// ListCertificates implements GET /v1/admin/certificates. When the expiring
// query parameter is present, only non-revoked certificates that expire within
// the given window are returned.
func (a *AdminAPI) ListCertificates(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "store is not configured")
		return
	}
	var cutoff time.Time
	if raw := strings.TrimSpace(r.URL.Query().Get("expiring")); raw != "" {
		window, err := parseExpiringWindow(raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "expiring must be a positive duration such as 720h or 30d")
			return
		}
		cutoff = a.now().UTC().Add(window)
	}
	certs, err := a.Store.ListCertificates(r.Context())
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	out := make([]adminCertificate, 0, len(certs))
	for _, cert := range certs {
		if !cutoff.IsZero() {
			if cert.Status == model.CertificateRevoked || cert.NotAfter.After(cutoff) {
				continue
			}
		}
		var revokedAt *time.Time
		if cert.RevokedAt != nil {
			utc := cert.RevokedAt.UTC()
			revokedAt = &utc
		}
		out = append(out, adminCertificate{
			ID:                cert.ID,
			PrimaryDomain:     cert.PrimaryDomain,
			KeyType:           cert.KeyType,
			Issuer:            cert.Issuer,
			Serial:            cert.Serial,
			FingerprintSHA256: cert.FingerprintSHA256,
			NotBefore:         cert.NotBefore,
			NotAfter:          cert.NotAfter,
			Status:            cert.Status,
			CurrentVersion:    cert.CurrentVersion,
			OrderID:           cert.OrderID,
			CreatedAt:         cert.CreatedAt,
			UpdatedAt:         cert.UpdatedAt,
			RevokedAt:         revokedAt,
		})
	}
	writeJSON(w, http.StatusOK, adminCertificateList{Certificates: out})
}

// PublishDashboard implements POST /v1/admin/dashboard/publish. It rebuilds
// the snapshot from SQLite and writes the page to the configured target so an
// operator can refresh the dashboard without waiting for the refresh interval.
func (a *AdminAPI) PublishDashboard(w http.ResponseWriter, r *http.Request) {
	if a.Dashboard == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeInternal,
			"dashboard publishing is not configured")
		return
	}
	snapshot, err := a.Dashboard.Publish(r.Context())
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal,
			"dashboard publish failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

type backupResponse struct {
	Out           string    `json:"out"`
	Format        string    `json:"format"`
	CreatedAt     time.Time `json:"created_at"`
	SchemaVersion int       `json:"schema_version"`
	DataDir       string    `json:"data_dir"`
	Files         int       `json:"files"`
	SizeBytes     int64     `json:"size_bytes"`
}

func nextBackupPath(dir string, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	base := "certwarden-" + now.UTC().Format("20060102T150405Z")
	for i := 0; i < 1000; i++ {
		name := base + ".tar.gz"
		if i > 0 {
			name = fmt.Sprintf("%s-%d.tar.gz", base, i)
		}
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return path, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", errors.New("backup: could not allocate a unique output filename")
}

// Backup implements POST /v1/admin/backup. It writes a new archive into the
// configured backup directory using the same backup.Create path as the CLI.
func (a *AdminAPI) Backup(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil || strings.TrimSpace(a.DataDir) == "" {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "backup is not configured; set data_dir and restart serve")
		return
	}
	snapshotter, ok := a.Store.(backup.Snapshotter)
	if !ok {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "backup snapshotter is not configured")
		return
	}
	backupDir := strings.TrimSpace(a.BackupDir)
	if backupDir == "" {
		backupDir = filepath.Join(a.DataDir, "backups")
	}
	out, err := nextBackupPath(backupDir, a.now().UTC())
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "prepare backup output failed")
		return
	}
	manifest, err := backup.Create(r.Context(), snapshotter, a.DataDir, out)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "backup failed: "+err.Error())
		return
	}
	info, err := os.Stat(out)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "stat backup output failed")
		return
	}
	response := backupResponse{
		Out:           out,
		Format:        manifest.Format,
		CreatedAt:     manifest.CreatedAt,
		SchemaVersion: manifest.SchemaVersion,
		DataDir:       manifest.DataDir,
		Files:         len(manifest.Files),
		SizeBytes:     info.Size(),
	}
	a.audit(r, "backup.create", out, map[string]any{
		"out":        out,
		"files":      response.Files,
		"size_bytes": response.SizeBytes,
	})
	writeJSON(w, http.StatusOK, response)
}

type verifyRequest struct {
	Dir                   string `json:"dir"`
	AllowExpired          bool   `json:"allow_expired"`
	AllowMissingMasterKey bool   `json:"allow_missing_master_key"`
}

// Verify implements POST /v1/admin/verify. It reuses recovery.Verify and
// supplies the configured master key when available; 200 carries ok=false with
// the detailed report when recovery checks fail.
func (a *AdminAPI) Verify(w http.ResponseWriter, r *http.Request) {
	var req verifyRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
			return
		}
	}
	dir := strings.TrimSpace(req.Dir)
	if dir == "" {
		dir = strings.TrimSpace(a.DataDir)
	}
	if dir == "" {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "verify is not configured; pass dir or set data_dir")
		return
	}
	opts := recovery.VerifyOptions{
		MasterKey:             a.MasterKey,
		AllowMissingMasterKey: req.AllowMissingMasterKey,
		AllowExpired:          req.AllowExpired,
		Now:                   a.now,
	}
	report, err := recovery.Verify(r.Context(), dir, opts)
	if report == nil {
		message := "verify failed"
		if err != nil {
			message = "verify failed: " + err.Error()
		}
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, message)
		return
	}
	if report.Certificates == nil {
		report.Certificates = []recovery.CertificateResult{}
	}
	a.audit(r, "verify.run", report.Dir, map[string]any{
		"ok":           report.OK,
		"certificates": len(report.Certificates),
		"warnings":     len(report.Warnings),
		"errors":       len(report.Errors),
	})
	writeJSON(w, http.StatusOK, report)
}

func (a *AdminAPI) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func cleanPatterns(patterns []string) []string {
	out := make([]string, 0, len(patterns))
	seen := map[string]bool{}
	for _, pattern := range patterns {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if pattern == "" || seen[pattern] {
			continue
		}
		seen[pattern] = true
		out = append(out, pattern)
	}
	return out
}

// nonNilStrings keeps OpenAPI array fields serialized as [] instead of null when
// the backing store has no rows. Strict clients deserialize the contract's
// `type: array` fields without accepting null.
func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func adminID(prefix string) string {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(raw)
}
