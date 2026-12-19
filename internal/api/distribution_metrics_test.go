package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestDistributionRoutesFeedDistributionMetrics closes the reserved-metrics gap
// called out in p55: certwarden_distribution_requests_total must be emitted by
// the agent-facing routes only, with the final response code as the label.
func TestDistributionRoutesFeedDistributionMetrics(t *testing.T) {
	a, metrics := monitoringAPI(t, nil)
	handler := a.Routes()

	// With no token service wired, the agent routes fail closed with 503.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/agent/certificates", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("certificates status = %d, want 503", rec.Code)
	}

	// Unauthenticated non-agent operational endpoints must not be counted as
	// distribution traffic.
	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", path, rec.Code)
		}
	}

	out := metrics.Render()
	if !strings.Contains(out, `certwarden_distribution_requests_total{code="503"} 1`) {
		t.Fatalf("503 distribution request not counted exactly once:\n%s", out)
	}
	if strings.Contains(out, `certwarden_distribution_requests_total{code="200"}`) {
		t.Fatalf("operational endpoints leaked into distribution metrics:\n%s", out)
	}

	// The open enrollment route is also part of the distribution surface; with
	// no enrollment service it returns 503 as well.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/enroll", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("enroll status = %d, want 503", rec.Code)
	}
	out = metrics.Render()
	if !strings.Contains(out, `certwarden_distribution_requests_total{code="503"} 2`) {
		t.Fatalf("enroll request not counted:\n%s", out)
	}
}
