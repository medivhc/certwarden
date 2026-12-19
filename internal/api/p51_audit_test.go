package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/orders"
)

func TestAdminCreateOrderRejectsOversizedBody(t *testing.T) {
	manager := &fakeOrderManager{}
	a := NewAdminAPI(nil)
	a.Orders = manager
	body := `{"names":["example.com"],"account_id":"` + strings.Repeat("a", maxJSONBody) + `"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "too large") {
		t.Fatalf("body = %s, want size error", rec.Body.String())
	}
	if manager.created != nil {
		t.Fatal("oversized request reached the order manager")
	}
}

func TestAdminCreateOrderRejectsTrailingJSON(t *testing.T) {
	manager := &fakeOrderManager{}
	a := NewAdminAPI(nil)
	a.Orders = manager
	body := `{"names":["example.com"]}{"names":["evil.example"]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if manager.created != nil {
		t.Fatal("multi-document request reached the order manager")
	}
}

func TestAdminCreateOrderDoesNotLeakInternalErrors(t *testing.T) {
	manager := &fakeOrderManager{err: errors.New("sqlite: disk I/O error at /var/secret/certwarden.db")}
	a := NewAdminAPI(nil)
	a.Orders = manager
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(`{"names":["example.com"]}`))
	req.Header.Set("Content-Type", "application/json")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	for _, secret := range []string{"sqlite", "disk", "/var/secret"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("response leaked %q: %s", secret, rec.Body.String())
		}
	}
}

func TestAdminCreateOrderKeepsValidationErrorsClientFacing(t *testing.T) {
	manager := &fakeOrderManager{err: fmt.Errorf("%w: names must be DNS", orders.ErrInvalidOrder)}
	a := NewAdminAPI(nil)
	a.Orders = manager
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(`{"names":["example.com"]}`))
	req.Header.Set("Content-Type", "application/json")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "names must be DNS") {
		t.Fatalf("body = %s, want validation detail", rec.Body.String())
	}
}

func TestAdminCreateOrderRejectsOverlongFields(t *testing.T) {
	a := NewAdminAPI(nil)
	a.Orders = &fakeOrderManager{}
	tests := []struct {
		name string
		body string
	}{
		{"account id", `{"names":["example.com"],"account_id":"` + strings.Repeat("a", 129) + `"}`},
		{"dns provider", `{"names":["example.com"],"dns_provider":"` + strings.Repeat("a", 129) + `"}`},
		{"idempotency key", `{"names":["example.com"],"idempotency_key":"` + strings.Repeat("a", 201) + `"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			a.Routes().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
