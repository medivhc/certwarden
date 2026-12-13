package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/health"
	"github.com/medivhc/certwarden/internal/telemetry"
)

type pingStore struct{ err error }

func (p pingStore) Ping(context.Context) error { return p.err }

func monitoringAPI(t *testing.T, pingErr error) (*AgentAPI, *telemetry.Metrics) {
	t.Helper()
	metrics := telemetry.NewMetrics()
	checker := health.NewChecker(health.StorePing(pingStore{err: pingErr}))
	a := NewAgentAPI(nil, nil, nil, nil)
	a.SetMonitoring(checker, metrics)
	return a, metrics
}

func TestReadyzReportsDependencyState(t *testing.T) {
	a, metrics := monitoringAPI(t, nil)
	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ready status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body health.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode readyz: %v", err)
	}
	if body.Status != health.StatusReady || len(body.Checks) != 1 || body.Checks[0].Name != "database" {
		t.Fatalf("readyz = %+v", body)
	}
	if got := metrics.Render(); !strings.Contains(got, `certwarden_http_requests_total{code="200",method="GET"} 1`) {
		t.Fatalf("readyz request not counted:\n%s", got)
	}

	a, _ = monitoringAPI(t, errors.New("database is locked"))
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("not-ready status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "database is locked") {
		t.Fatalf("not-ready body = %s", rec.Body.String())
	}
}

// TestHealthzContentTypeMatchesContract guards docs/openapi.yaml's text/plain
// media type. Calling WriteHeader before Write disables net/http's automatic
// content sniffing, so the handler must set the header itself.
func TestHealthzContentTypeMatchesContract(t *testing.T) {
	rec := httptest.NewRecorder()
	NewAgentAPI(nil, nil, nil, nil).Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Fatalf("healthz Content-Type = %q, want text/plain", got)
	}
	if got := rec.Body.String(); got != "ok\n" {
		t.Fatalf("healthz body = %q, want %q", got, "ok\n")
	}
}

func TestMetricsEndpoint(t *testing.T) {
	a, metrics := monitoringAPI(t, nil)
	metrics.ObserveRenewal("succeeded")
	// A separate request is counted by the middleware; the /metrics request
	// itself is only recorded after its response has completed.
	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`certwarden_renewals_total{result="succeeded"} 1`,
		`certwarden_http_requests_total{code="200",method="GET"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q:\n%s", want, body)
		}
	}
}

func TestDefaultMonitoringEndpointsAreSafe(t *testing.T) {
	a := NewAgentAPI(nil, nil, nil, nil)
	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("default readyz status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("default metrics status = %d", rec.Code)
	}
}

// TestDefaultMetricsRegistryIsShared guards the default (Metrics == nil) path:
// the middleware and /metrics must agree on one registry, otherwise request
// counters are silently recorded into a registry the exposition never reads.
func TestDefaultMetricsRegistryIsShared(t *testing.T) {
	handler := NewAgentAPI(nil, nil, nil, nil).Routes()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, `certwarden_http_requests_total{code="200",method="GET"} 1`) {
		t.Fatalf("default metrics registry does not expose middleware counters:\n%s", body)
	}
}
