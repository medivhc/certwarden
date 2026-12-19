package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsRenderIsDeterministic(t *testing.T) {
	m := NewMetrics()
	m.ObserveRenewal("failed")
	m.ObserveRenewal("succeeded")
	m.ObserveRenewal("succeeded")
	m.ObserveCertificateExpiry("example.com", 3600)
	m.ObserveOrder("valid", "dns-01")

	out := m.Render()
	for _, want := range []string{
		"# HELP certwarden_renewals_total Certificate renewal attempts by result.",
		"# TYPE certwarden_renewals_total counter",
		`certwarden_renewals_total{result="succeeded"} 2`,
		`certwarden_renewals_total{result="failed"} 1`,
		`certwarden_certificate_expiry_seconds{domain="example.com"} 3600`,
		`certwarden_orders_total{challenge="dns-01",status="valid"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Render missing %q\n%s", want, out)
		}
	}
	if again := m.Render(); again != out {
		t.Fatal("Render is not deterministic")
	}
}

func TestSchedulerTickMetric(t *testing.T) {
	m := NewMetrics()
	m.ObserveSchedulerTick(1500 * time.Millisecond)
	out := m.Render()
	for _, want := range []string{
		"# HELP certwarden_scheduler_tick_seconds Duration of the last renewal scheduler scan in seconds.",
		"# TYPE certwarden_scheduler_tick_seconds gauge",
		"certwarden_scheduler_tick_seconds 1.5",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Render missing %q\n%s", want, out)
		}
	}
}

func TestMetricsHandlerAndMiddleware(t *testing.T) {
	m := NewMetrics()
	h := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/agent/reports", nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := m.Render(); !strings.Contains(got, `certwarden_http_requests_total{code="201",method="POST"} 1`) {
		t.Fatalf("middleware metric missing:\n%s", got)
	}

	rec = httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain; version=0.0.4") {
		t.Fatalf("Content-Type = %q", got)
	}
	if !strings.Contains(rec.Body.String(), "certwarden_http_requests_total") {
		t.Fatalf("body = %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /metrics status = %d, want 405", rec.Code)
	}
}

func TestDistributionMiddlewareRecordsResponseCode(t *testing.T) {
	m := NewMetrics()
	h := m.DistributionMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/agent/certificates", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
	out := m.Render()
	for _, want := range []string{
		"# HELP certwarden_distribution_requests_total Agent distribution API requests by response code.",
		"# TYPE certwarden_distribution_requests_total counter",
		`certwarden_distribution_requests_total{code="503"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("Render missing %q\n%s", want, out)
		}
	}

	// A handler that never calls WriteHeader defaults to 200.
	h = m.DistributionMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/agent/certificates", nil))
	if got := m.Render(); !strings.Contains(got, `certwarden_distribution_requests_total{code="200"} 1`) {
		t.Fatalf("implicit 200 not recorded:\n%s", got)
	}

	// A nil registry must not panic.
	var nilMetrics *Metrics
	nilMetrics.DistributionMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func TestMetricsLabelEscaping(t *testing.T) {
	m := NewMetrics()
	m.SetAgentLastSeen(`edge"1\west`, time.Unix(1700000000, 0))
	out := m.Render()
	want := `certwarden_agent_last_seen_seconds{agent="edge\"1\\west"} 1.7e+09`
	if !strings.Contains(out, want) {
		t.Fatalf("escaped label missing %q:\n%s", want, out)
	}
}

func TestAgentLifecycleMetricsReplaceSeries(t *testing.T) {
	m := NewMetrics()
	m.SetAgentTotal("active", 3)
	m.SetAgentTotal("revoked", 1)
	m.SetAgentLastSeenSeries(map[string]time.Time{
		`edge"a`: time.Unix(1700000000, 0),
		"edge-b": time.Unix(1700000100, 0),
	})
	out := m.Render()
	for _, want := range []string{
		`certwarden_agents_total{status="active"} 3`,
		`certwarden_agents_total{status="revoked"} 1`,
		`certwarden_agent_last_seen_seconds{agent="edge\"a"} 1.7e+09`,
		`certwarden_agent_last_seen_seconds{agent="edge-b"} 1.7000001e+09`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Render missing %q\n%s", want, out)
		}
	}

	// A later refresh must drop labels for retired agents instead of leaving
	// a stale series that pages forever.
	m.SetAgentLastSeenSeries(map[string]time.Time{"edge-c": time.Unix(1700000200, 0)})
	out = m.Render()
	if strings.Contains(out, `agent="edge\"a"`) || strings.Contains(out, `agent="edge-b"`) {
		t.Fatalf("stale agent series survived:\n%s", out)
	}
	if !strings.Contains(out, `certwarden_agent_last_seen_seconds{agent="edge-c"} 1.7000002e+09`) {
		t.Fatalf("new agent series missing:\n%s", out)
	}
	if !strings.Contains(out, `certwarden_agents_total{status="active"} 3`) {
		t.Fatalf("agent totals changed on last-seen replace:\n%s", out)
	}
}

func TestNilMetricsIsSafe(t *testing.T) {
	var m *Metrics
	m.ObserveRenewal("x")
	if out := m.Render(); out != "" {
		t.Fatalf("nil Render = %q", out)
	}
}
