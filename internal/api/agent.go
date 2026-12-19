package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/distribution"
	"github.com/medivhc/certwarden/internal/health"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/telemetry"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// EnrollmentService handles one-time enrollment and refresh-token rotation.
type EnrollmentService interface {
	Enroll(ctx context.Context, req protocol.EnrollRequest) (*protocol.EnrollResponse, error)
	Refresh(ctx context.Context, req protocol.RefreshRequest) (*protocol.RefreshResponse, error)
}

// CertificateSource resolves authorized certificate metadata and bundles.
type CertificateSource interface {
	ListForAgent(ctx context.Context, agentID, domain string) ([]protocol.CertificateMeta, error)
	BundleForAgent(ctx context.Context, agentID, certID, etag string) (*protocol.Bundle, string, error)
}

// ReportSink accepts agent observations and early-renewal requests.
type ReportSink interface {
	RecordReport(ctx context.Context, agentID string, report protocol.AgentReport) error
	RequestRenewal(ctx context.Context, agentID, certID, reason string, daysLeft int) (*protocol.RenewalResponse, error)
}

// AgentDirectory resolves the registered agent used for proof-of-possession.
type AgentDirectory interface {
	GetAgent(ctx context.Context, id string) (*model.Agent, error)
}

// AgentAPI is the only network-exposed HTTP API.
type AgentAPI struct {
	Tokens       auth.TokenService
	Enrollment   EnrollmentService
	Certificates CertificateSource
	Reports      ReportSink
	Agents       AgentDirectory
	Now          func() time.Time

	// Health answers /readyz. A nil checker reports ready, which keeps the
	// historical constructor usable in tests.
	Health *health.Checker
	// Metrics feeds /metrics and records HTTP request counters. A nil registry
	// exposes an empty but valid endpoint.
	Metrics *telemetry.Metrics
}

// NewAgentAPI constructs the agent-facing handler set.
func NewAgentAPI(tokens auth.TokenService, enrollment EnrollmentService, certs CertificateSource, reports ReportSink) *AgentAPI {
	return &AgentAPI{Tokens: tokens, Enrollment: enrollment, Certificates: certs, Reports: reports, Now: time.Now}
}

// SetMonitoring wires readiness checks and metrics into the API.
func (a *AgentAPI) SetMonitoring(checker *health.Checker, metrics *telemetry.Metrics) {
	if a == nil {
		return
	}
	a.Health = checker
	a.Metrics = metrics
	if checker != nil && metrics != nil {
		// Every /readyz probe feeds certwarden_health_checks_total. The
		// observer is attached to the checker so programmatic Ready calls used
		// by tests and health probes are counted the same way.
		checker.SetObserver(func(status health.Status) {
			metrics.ObserveHealth(string(status))
		})
	}
}

// SetAgents wires the agent directory used by the PoP middleware.
func (a *AgentAPI) SetAgents(directory AgentDirectory, now func() time.Time) {
	if a == nil {
		return
	}
	a.Agents = directory
	if now != nil {
		a.Now = now
	}
}

// Routes returns the agent API mux.
func (a *AgentAPI) Routes() http.Handler {
	// Resolve the defaults once and share them between the middleware and the
	// /metrics handler. Resolving independently would record request counters
	// into a registry the exposition never reads when Metrics is nil.
	checker := a.Health
	if checker == nil {
		checker = health.NewChecker()
	}
	metrics := a.Metrics
	if metrics == nil {
		metrics = telemetry.NewMetrics()
	}
	local := *a
	local.Health = checker
	local.Metrics = metrics

	table := local.wrapAgentAuth(local.agentRouteTable())
	table = local.wrapDistributionMetrics(table)
	var handler http.Handler = newMux(table)
	handler = metrics.Middleware(handler)
	return tracing.Middleware(handler)
}

// Enroll implements POST /v1/agent/enroll.
func (a *AgentAPI) Enroll(w http.ResponseWriter, r *http.Request) {
	if a.Enrollment == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "enrollment is not configured")
		return
	}
	var req protocol.EnrollRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	resp, err := a.Enrollment.Enroll(r.Context(), req)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

// Refresh implements POST /v1/agent/token/refresh.
func (a *AgentAPI) Refresh(w http.ResponseWriter, r *http.Request) {
	if a.Enrollment == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "enrollment is not configured")
		return
	}
	var req protocol.RefreshRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	resp, err := a.Enrollment.Refresh(r.Context(), req)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// ListCertificates implements GET /v1/agent/certificates.
func (a *AgentAPI) ListCertificates(w http.ResponseWriter, r *http.Request) {
	agent, ok := agentFromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, protocol.CodeUnauthenticated, "agent context is missing")
		return
	}
	if a.Certificates == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "certificate distribution is not configured")
		return
	}
	certs, err := a.Certificates.ListForAgent(r.Context(), agent.ID, r.URL.Query().Get("domain"))
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.CertificateList{Certificates: certs})
}

// GetCertificate implements GET /v1/agent/certificates/{certID}.
func (a *AgentAPI) GetCertificate(w http.ResponseWriter, r *http.Request) {
	agent, ok := agentFromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, protocol.CodeUnauthenticated, "agent context is missing")
		return
	}
	if a.Certificates == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "certificate distribution is not configured")
		return
	}
	certID := r.PathValue("certID")
	certs, err := a.Certificates.ListForAgent(r.Context(), agent.ID, "")
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	for _, cert := range certs {
		if cert.ID == certID {
			writeJSON(w, http.StatusOK, cert)
			return
		}
	}
	writeError(w, r, http.StatusNotFound, protocol.CodeNotFound, "certificate not found")
}

// GetBundle implements GET /v1/agent/certificates/{certID}/bundle.
func (a *AgentAPI) GetBundle(w http.ResponseWriter, r *http.Request) {
	agent, ok := agentFromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, protocol.CodeUnauthenticated, "agent context is missing")
		return
	}
	if a.Certificates == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "certificate distribution is not configured")
		return
	}
	bundle, etag, err := a.Certificates.BundleForAgent(r.Context(), agent.ID, r.PathValue("certID"), r.Header.Get("If-None-Match"))
	if errors.Is(err, distribution.ErrNotModified) {
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("X-CW-Fingerprint", bundle.FingerprintSHA256)
	w.Header().Set("Content-Type", "application/vnd.certwarden.bundle+json")
	writeJSON(w, http.StatusOK, bundle)
}

// Report implements POST /v1/agent/reports.
func (a *AgentAPI) Report(w http.ResponseWriter, r *http.Request) {
	agent, ok := agentFromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, protocol.CodeUnauthenticated, "agent context is missing")
		return
	}
	if a.Reports == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "reports are not configured")
		return
	}
	var report protocol.AgentReport
	if err := decodeJSON(r, &report); err != nil {
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
		return
	}
	if err := a.Reports.RecordReport(r.Context(), agent.ID, report); err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// RequestRenewal implements POST /v1/agent/certificates/{certID}/renew-request.
func (a *AgentAPI) RequestRenewal(w http.ResponseWriter, r *http.Request) {
	agent, ok := agentFromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, protocol.CodeUnauthenticated, "agent context is missing")
		return
	}
	if a.Reports == nil {
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "renewal requests are not configured")
		return
	}
	var req protocol.RenewRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
			return
		}
	}
	resp, err := a.Reports.RequestRenewal(r.Context(), agent.ID, r.PathValue("certID"), req.Reason, req.DaysLeft)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, resp)
}

// Healthz reports process liveness.
func (a *AgentAPI) Healthz(w http.ResponseWriter, _ *http.Request) {
	// Set the media type explicitly: calling WriteHeader before Write disables
	// net/http's content sniffing, and docs/openapi.yaml declares text/plain.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

// authenticate verifies the access token, agent identity, and CW1 request
// signature. The body is buffered (bounded) so the handler can decode it after
// signature verification.
func (a *AgentAPI) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.Tokens == nil || a.Agents == nil {
			writeError(w, r, http.StatusServiceUnavailable, protocol.CodeBadRequest, "agent authentication is not configured")
			return
		}
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			writeError(w, r, http.StatusUnauthorized, protocol.CodeUnauthenticated, "missing bearer access token")
			return
		}
		now := time.Now
		if a.Now != nil {
			now = a.Now
		}
		claims, err := a.Tokens.VerifyAccess(strings.TrimSpace(strings.TrimPrefix(header, "Bearer ")), now())
		if err != nil {
			writeServiceError(w, r, err)
			return
		}
		agentHeader := r.Header.Get("X-CW-Agent")
		if agentHeader == "" || agentHeader != claims.Subject {
			writeError(w, r, http.StatusUnauthorized, protocol.CodeUnauthenticated, "X-CW-Agent does not match the access token")
			return
		}
		agent, err := a.Agents.GetAgent(r.Context(), claims.Subject)
		if err != nil {
			writeError(w, r, http.StatusUnauthorized, protocol.CodeUnauthenticated, "agent is not registered")
			return
		}
		if agent.Status != model.AgentActive {
			writeError(w, r, http.StatusForbidden, protocol.CodeAgentRevoked, "agent is revoked")
			return
		}
		const maxBody = 1 << 20
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "read request body")
			return
		}
		if len(body) > maxBody {
			writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, "request body is too large")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if err := a.Tokens.VerifyRequestSignature(agent, r, body, now()); err != nil {
			writeServiceError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(withAgent(r.Context(), agent)))
	})
}

type agentContextKey struct{}

func withAgent(ctx context.Context, agent *model.Agent) context.Context {
	return context.WithValue(ctx, agentContextKey{}, agent)
}

func agentFromContext(ctx context.Context) (*model.Agent, bool) {
	agent, ok := ctx.Value(agentContextKey{}).(*model.Agent)
	return agent, ok && agent != nil
}

// maxJSONBody bounds request bodies decoded by the HTTP API. The exact byte
// limit is also enforced before decoding so oversized payloads fail closed
// instead of being silently truncated.
const maxJSONBody = 1 << 20

func decodeJSON(r *http.Request, out any) error {
	if r == nil || r.Body == nil {
		return errors.New("request body is required")
	}
	if r.ContentLength > maxJSONBody {
		return errors.New("request body is too large")
	}
	contentType := r.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "application/json" {
		return errors.New("Content-Type must be application/json")
	}
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBody+1))
	if err != nil {
		return errors.New("read request body")
	}
	if len(body) > maxJSONBody {
		return errors.New("request body is too large")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}
