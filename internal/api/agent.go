package api

import (
	"context"
	"net/http"

	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/health"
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

// AgentAPI is the only network-exposed HTTP API.
type AgentAPI struct {
	Tokens       auth.TokenService
	Enrollment   EnrollmentService
	Certificates CertificateSource
	Reports      ReportSink

	// Health answers /readyz. A nil checker reports ready, which keeps the
	// historical constructor usable in tests.
	Health *health.Checker
	// Metrics feeds /metrics and records HTTP request counters. A nil registry
	// exposes an empty but valid endpoint.
	Metrics *telemetry.Metrics
}

// NewAgentAPI constructs the agent-facing handler set.
func NewAgentAPI(tokens auth.TokenService, enrollment EnrollmentService, certs CertificateSource, reports ReportSink) *AgentAPI {
	return &AgentAPI{Tokens: tokens, Enrollment: enrollment, Certificates: certs, Reports: reports}
}

// SetMonitoring wires readiness checks and metrics into the API.
func (a *AgentAPI) SetMonitoring(checker *health.Checker, metrics *telemetry.Metrics) {
	if a == nil {
		return
	}
	a.Health = checker
	a.Metrics = metrics
}

// Routes returns the agent API mux.
func (a *AgentAPI) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/agent/enroll", a.Enroll)
	mux.HandleFunc("POST /v1/agent/token/refresh", a.Refresh)
	mux.HandleFunc("GET /v1/agent/certificates", a.ListCertificates)
	mux.HandleFunc("GET /v1/agent/certificates/{certID}/bundle", a.GetBundle)
	mux.HandleFunc("POST /v1/agent/reports", a.Report)
	mux.HandleFunc("POST /v1/agent/certificates/{certID}/renew-request", a.RequestRenewal)
	mux.HandleFunc("GET /healthz", a.Healthz)

	checker := a.Health
	if checker == nil {
		checker = health.NewChecker()
	}
	mux.Handle("GET /readyz", checker)

	metrics := a.Metrics
	if metrics == nil {
		metrics = telemetry.NewMetrics()
	}
	mux.Handle("GET /metrics", metrics.Handler())

	var handler http.Handler = mux
	handler = metrics.Middleware(handler)
	return tracing.Middleware(handler)
}

// Enroll implements POST /v1/agent/enroll.
func (a *AgentAPI) Enroll(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// Refresh implements POST /v1/agent/token/refresh.
func (a *AgentAPI) Refresh(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// ListCertificates implements GET /v1/agent/certificates.
func (a *AgentAPI) ListCertificates(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// GetBundle implements GET /v1/agent/certificates/{certID}/bundle.
func (a *AgentAPI) GetBundle(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// Report implements POST /v1/agent/reports.
func (a *AgentAPI) Report(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// RequestRenewal implements POST /v1/agent/certificates/{certID}/renew-request.
func (a *AgentAPI) RequestRenewal(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// Healthz reports process liveness.
func (a *AgentAPI) Healthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}
