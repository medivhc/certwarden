package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

// TestOpenAPISpotCheckP44 exercises five documented endpoints through the real
// route table and compares the observed status, body shape, and error model
// with docs/openapi.yaml. It complements the static contract tests: those prove
// the document and route table agree, while this test proves a representative
// request actually produces the documented response.
func TestOpenAPISpotCheckP44(t *testing.T) {
	st := openAdminTestStore(t)
	admin := NewAdminAPI(st)
	admin.Orders = &fakeOrderManager{}
	routes := admin.Routes()

	t.Run("GET /v1/admin/status", func(t *testing.T) {
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/admin/status", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		assertTopLevelKeys(t, rec.Body.Bytes(), "version", "time", "uptime_seconds", "agents", "certificates")
	})

	t.Run("GET /v1/admin/audit", func(t *testing.T) {
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/admin/audit?limit=0", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s, want 400 for limit=0", rec.Code, rec.Body.String())
		}
		assertErrorCode(t, rec.Body.Bytes(), "bad_request")
	})

	t.Run("POST /v1/admin/orders", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders",
			strings.NewReader(`{"names":["example.com"],"challenge":"http-01"}`))
		req.Header.Set("Content-Type", "application/json")
		routes.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d body=%s, want 202", rec.Code, rec.Body.String())
		}
		assertTopLevelKeys(t, rec.Body.Bytes(), "order_id", "status", "names", "challenge_type", "trigger")
	})

	t.Run("POST /v1/admin/orders/{id}/continue", func(t *testing.T) {
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/admin/orders/ord_1/continue", nil))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d body=%s, want 204", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("204 response has a body: %q", rec.Body.String())
		}
	})

	t.Run("POST /v1/admin/dashboard/publish", func(t *testing.T) {
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/admin/dashboard/publish", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d body=%s, want 503 when dashboard publishing is not configured", rec.Code, rec.Body.String())
		}
		assertErrorCode(t, rec.Body.Bytes(), "internal_error")
	})
}

func assertTopLevelKeys(t *testing.T, body []byte, want ...string) {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, body)
	}
	got := make([]string, 0, len(obj))
	for key := range obj {
		got = append(got, key)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("top-level keys = %v, want %v", got, want)
	}
}

func assertErrorCode(t *testing.T, body []byte, want string) {
	t.Helper()
	var envelope struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode ErrorEnvelope: %v\n%s", err, body)
	}
	if envelope.Error.Code != want {
		t.Fatalf("error.code = %q, want %q (body=%s)", envelope.Error.Code, want, body)
	}
	if envelope.Error.Message == "" {
		t.Fatal("error.message is empty")
	}
}
