package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/orders"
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

// AddDNSProvider implements POST /v1/admin/providers.
func (a *AdminAPI) AddDNSProvider(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// AddDomain implements POST /v1/admin/domains.
func (a *AdminAPI) AddDomain(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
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

// Backup implements POST /v1/admin/backup.
func (a *AdminAPI) Backup(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// Verify implements POST /v1/admin/verify.
func (a *AdminAPI) Verify(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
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
