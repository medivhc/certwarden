package api

import (
	"net/http"
	"strings"

	"github.com/medivhc/certwarden/internal/health"
	"github.com/medivhc/certwarden/internal/telemetry"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// route is one method + path pattern served by an API mux. Keeping the
// registration table separate from Routes makes the public API surface
// testable: docs/openapi.yaml is checked against the same entries in
// openapi_test.go, so a handler cannot be added or removed without updating the
// contract.
type route struct {
	method    string
	pattern   string
	handler   http.Handler
	agentAuth bool
}

// openRoute registers an endpoint that does not require an agent access token.
func openRoute(method, pattern string, handler http.Handler) route {
	return route{method: method, pattern: pattern, handler: handler}
}

// agentRoute registers an endpoint behind AgentAPI.authenticate.
func agentRoute(method, pattern string, handler http.Handler) route {
	return route{method: method, pattern: pattern, handler: handler, agentAuth: true}
}

// jsonErrorMux keeps the ServeMux route table while replacing its plain-text
// 404/405 fallbacks with the documented JSON ErrorEnvelope. Matched requests
// still go through ServeMux.ServeHTTP so r.PathValue works unchanged.
type jsonErrorMux struct {
	mux *http.ServeMux
}

func newMux(routes []route) http.Handler {
	mux := http.NewServeMux()
	for _, rt := range routes {
		mux.Handle(rt.method+" "+rt.pattern, rt.handler)
	}
	return &jsonErrorMux{mux: mux}
}

func (m *jsonErrorMux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h, pattern := m.mux.Handler(r)
	if pattern != "" {
		m.mux.ServeHTTP(w, r)
		return
	}
	// ServeMux.Handler returns an empty pattern for both its 404 and 405
	// fallbacks. Probe the built-in handler to keep its Allow header decision
	// (including HEAD-on-GET semantics) without emitting its plain-text body.
	probe := &statusProbe{header: make(http.Header)}
	h.ServeHTTP(probe, r)
	if probe.status == http.StatusMethodNotAllowed {
		if allow := probe.header.Get("Allow"); allow != "" {
			w.Header().Set("Allow", allow)
		}
		writeError(w, r, http.StatusMethodNotAllowed, protocol.CodeMethodNotAllowed, "method not allowed")
		return
	}
	writeError(w, r, http.StatusNotFound, protocol.CodeNotFound, "not found")
}

type statusProbe struct {
	header http.Header
	status int
}

func (p *statusProbe) Header() http.Header { return p.header }

func (p *statusProbe) WriteHeader(status int) { p.status = status }

func (p *statusProbe) Write(b []byte) (int, error) {
	if p.status == 0 {
		p.status = http.StatusOK
	}
	return len(b), nil
}

// adminRouteTable is the authoritative list of admin socket endpoints.
func (a *AdminAPI) adminRouteTable() []route {
	return []route{
		openRoute(http.MethodGet, "/v1/admin/status", http.HandlerFunc(a.Status)),
		openRoute(http.MethodGet, "/v1/admin/agents", http.HandlerFunc(a.ListAgents)),
		openRoute(http.MethodGet, "/v1/admin/audit", http.HandlerFunc(a.ListAudit)),
		openRoute(http.MethodGet, "/v1/admin/providers", http.HandlerFunc(a.ListDNSProviders)),
		openRoute(http.MethodPost, "/v1/admin/providers", http.HandlerFunc(a.AddDNSProvider)),
		openRoute(http.MethodGet, "/v1/admin/domains", http.HandlerFunc(a.ListDomains)),
		openRoute(http.MethodPost, "/v1/admin/domains", http.HandlerFunc(a.AddDomain)),
		openRoute(http.MethodPost, "/v1/admin/agents", http.HandlerFunc(a.CreateAgent)),
		openRoute(http.MethodPost, "/v1/admin/agents/{id}/grants", http.HandlerFunc(a.ReplaceGrants)),
		openRoute(http.MethodPost, "/v1/admin/agents/{id}/revoke", http.HandlerFunc(a.RevokeAgent)),
		openRoute(http.MethodPost, "/v1/admin/orders", http.HandlerFunc(a.CreateOrder)),
		openRoute(http.MethodGet, "/v1/admin/orders/{id}", http.HandlerFunc(a.GetOrder)),
		openRoute(http.MethodPost, "/v1/admin/orders/{id}/continue", http.HandlerFunc(a.ContinueOrder)),
		openRoute(http.MethodGet, "/v1/admin/certificates", http.HandlerFunc(a.ListCertificates)),
		openRoute(http.MethodPost, "/v1/admin/certificates/{id}/renew", http.HandlerFunc(a.RenewCertificate)),
		openRoute(http.MethodPost, "/v1/admin/certificates/{id}/revoke", http.HandlerFunc(a.RevokeCertificate)),
		openRoute(http.MethodPost, "/v1/admin/dashboard/publish", http.HandlerFunc(a.PublishDashboard)),
		openRoute(http.MethodPost, "/v1/admin/backup", http.HandlerFunc(a.Backup)),
		openRoute(http.MethodPost, "/v1/admin/verify", http.HandlerFunc(a.Verify)),
	}
}

// agentRouteTable is the authoritative list of network-facing endpoints.
func (a *AgentAPI) agentRouteTable() []route {
	checker := a.Health
	if checker == nil {
		checker = health.NewChecker()
	}
	metrics := a.Metrics
	if metrics == nil {
		metrics = telemetry.NewMetrics()
	}
	return []route{
		openRoute(http.MethodPost, "/v1/agent/enroll", http.HandlerFunc(a.Enroll)),
		openRoute(http.MethodPost, "/v1/agent/token/refresh", http.HandlerFunc(a.Refresh)),
		agentRoute(http.MethodGet, "/v1/agent/certificates", http.HandlerFunc(a.ListCertificates)),
		agentRoute(http.MethodGet, "/v1/agent/certificates/{certID}", http.HandlerFunc(a.GetCertificate)),
		agentRoute(http.MethodGet, "/v1/agent/certificates/{certID}/bundle", http.HandlerFunc(a.GetBundle)),
		agentRoute(http.MethodPost, "/v1/agent/reports", http.HandlerFunc(a.Report)),
		agentRoute(http.MethodPost, "/v1/agent/certificates/{certID}/renew-request", http.HandlerFunc(a.RequestRenewal)),
		openRoute(http.MethodGet, "/healthz", http.HandlerFunc(a.Healthz)),
		openRoute(http.MethodGet, "/readyz", checker),
		openRoute(http.MethodGet, "/metrics", metrics.Handler()),
	}
}

// wrapAgentAuth applies AgentAPI.authenticate to every agentRoute entry. The
// route table stays declarative while the mux still sees the same guarded
// handlers as before.
func (a *AgentAPI) wrapAgentAuth(routes []route) []route {
	wrapped := make([]route, 0, len(routes))
	for _, rt := range routes {
		if rt.agentAuth {
			rt.handler = a.authenticate(rt.handler)
		}
		wrapped = append(wrapped, rt)
	}
	return wrapped
}

// wrapDistributionMetrics records the response code of every /v1/agent/ route
// in certwarden_distribution_requests_total. Health, readiness, and /metrics
// are operational endpoints rather than distribution traffic, so they stay
// outside this family. Apply it after wrapAgentAuth so rejected tokens are
// counted too.
func (a *AgentAPI) wrapDistributionMetrics(routes []route) []route {
	wrapped := make([]route, 0, len(routes))
	for _, rt := range routes {
		if strings.HasPrefix(rt.pattern, "/v1/agent/") {
			rt.handler = a.Metrics.DistributionMiddleware(rt.handler)
		}
		wrapped = append(wrapped, rt)
	}
	return wrapped
}
