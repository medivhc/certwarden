package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeJSONRequiresJSONContentType(t *testing.T) {
	accepted := []string{
		"application/json",
		"application/json; charset=utf-8",
		"Application/JSON ; charset=utf-8",
	}
	for _, ct := range accepted {
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(`{"names":["example.com"]}`))
		req.Header.Set("Content-Type", ct)
		var out struct {
			Names []string `json:"names"`
		}
		if err := decodeJSON(req, &out); err != nil {
			t.Errorf("Content-Type %q: decodeJSON error = %v", ct, err)
			continue
		}
		if len(out.Names) != 1 || out.Names[0] != "example.com" {
			t.Errorf("Content-Type %q: decoded = %+v", ct, out)
		}
	}

	rejected := []string{
		"",
		"text/plain",
		"application/x-www-form-urlencoded",
		"application/jsonx",
		"application/json; charset",
	}
	for _, ct := range rejected {
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(`{"names":["example.com"]}`))
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		var out struct {
			Names []string `json:"names"`
		}
		err := decodeJSON(req, &out)
		if err == nil {
			t.Errorf("Content-Type %q: decodeJSON succeeded, want rejection", ct)
			continue
		}
		if !strings.Contains(err.Error(), "Content-Type must be application/json") {
			t.Errorf("Content-Type %q: error = %q, want content-type message", ct, err.Error())
		}
	}
}

func TestJSONEndpointsRejectNonJSONContentType(t *testing.T) {
	manager := &fakeOrderManager{}
	a := NewAdminAPI(nil)
	a.Orders = manager
	a.Version = "test"
	a.Started = a.now()
	routes := a.Routes()

	for _, tc := range []struct {
		name        string
		contentType string
	}{
		{name: "missing", contentType: ""},
		{name: "text/plain", contentType: "text/plain"},
		{name: "form", contentType: "application/x-www-form-urlencoded"},
	} {
		t.Run("create order "+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(`{"names":["example.com"]}`))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			routes.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body=%s, want 400", rec.Code, rec.Body.String())
			}
			assertErrorCode(t, rec.Body.Bytes(), "bad_request")
			if !strings.Contains(rec.Body.String(), "Content-Type must be application/json") {
				t.Fatalf("body = %s, want content-type error", rec.Body.String())
			}
			if manager.created != nil {
				t.Fatal("invalid content type reached the order manager")
			}
		})
	}

	t.Run("continue order with body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders/ord_1/continue", strings.NewReader(`{"cancel":true}`))
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s, want 400", rec.Code, rec.Body.String())
		}
		assertErrorCode(t, rec.Body.Bytes(), "bad_request")
	})

	t.Run("optional empty body stays accepted", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders/ord_1/continue", nil)
		routes.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d body=%s, want 204", rec.Code, rec.Body.String())
		}
	})

	t.Run("verify rejects non-json body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/verify", strings.NewReader(`{"dir":"/tmp"}`))
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s, want 400", rec.Code, rec.Body.String())
		}
		assertErrorCode(t, rec.Body.Bytes(), "bad_request")
	})

	t.Run("json with charset accepted", func(t *testing.T) {
		manager.created = nil
		req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(`{"names":["example.com"]}`))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d body=%s, want 202", rec.Code, rec.Body.String())
		}
		if manager.created == nil {
			t.Fatal("valid JSON request did not reach the order manager")
		}
	})
}
