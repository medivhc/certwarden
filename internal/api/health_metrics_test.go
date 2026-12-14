package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestReadyzFeedsHealthMetrics closes the p49/p55 gap where
// certwarden_health_checks_total was documented but never emitted. Both the
// 200 and 503 paths must increment the aggregate status label.
func TestReadyzFeedsHealthMetrics(t *testing.T) {
	a, metrics := monitoringAPI(t, nil)
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("readyz status = %d, body = %s", rec.Code, rec.Body.String())
		}
	}
	out := metrics.Render()
	if !strings.Contains(out, `certwarden_health_checks_total{status="ready"} 2`) {
		t.Fatalf("ready probes not observed:\n%s", out)
	}

	a, metrics = monitoringAPI(t, errors.New("database is locked"))
	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("not-ready status = %d, want 503", rec.Code)
	}
	out = metrics.Render()
	if !strings.Contains(out, `certwarden_health_checks_total{status="not_ready"} 1`) {
		t.Fatalf("failed probe not observed:\n%s", out)
	}
	if strings.Contains(out, `certwarden_health_checks_total{status="ready"}`) {
		t.Fatalf("failed probe also counted as ready:\n%s", out)
	}
}
