package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/orders"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type fakeOrderManager struct {
	created   *orders.CreateRequest
	order     *model.Order
	continued string
	canceled  string
	err       error
}

func (f *fakeOrderManager) Create(_ context.Context, req orders.CreateRequest) (*model.Order, error) {
	f.created = &req
	if f.err != nil {
		return nil, f.err
	}
	if f.order != nil {
		return f.order, nil
	}
	return &model.Order{
		ID:            "ord_test",
		Domains:       req.Names,
		ChallengeType: req.ChallengeType,
		Status:        model.OrderQueued,
		Trigger:       req.Trigger,
	}, nil
}

func (f *fakeOrderManager) ContinueManual(_ context.Context, orderID string) error {
	f.continued = orderID
	return f.err
}

func (f *fakeOrderManager) Cancel(_ context.Context, orderID string) error {
	f.canceled = orderID
	return f.err
}

type fakeRenewalManager struct {
	certID  string
	trigger model.RenewalTrigger
	at      time.Time
}

func (f *fakeRenewalManager) Schedule(_ context.Context, certID string, trigger model.RenewalTrigger, at time.Time) (*model.Renewal, error) {
	f.certID = certID
	f.trigger = trigger
	f.at = at
	return &model.Renewal{ID: "ren_test", CertificateID: certID, Status: model.RenewalScheduled, ScheduledAt: at}, nil
}

func TestAdminCreateOrder(t *testing.T) {
	manager := &fakeOrderManager{}
	a := NewAdminAPI(nil)
	a.Orders = manager
	body := `{"names":["example.com"],"challenge":"http-01","trigger":"agent","idempotency_key":"idem"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if manager.created == nil || manager.created.ChallengeType != protocol.ChallengeHTTP01 {
		t.Fatalf("created = %+v", manager.created)
	}
	if manager.created.Trigger != model.OrderTriggerAgent || manager.created.IdempotencyKey != "idem" {
		t.Fatalf("created = %+v", manager.created)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out["order_id"] != "ord_test" {
		t.Fatalf("response = %v", out)
	}
}

func TestAdminCreateOrderRejectsBadChallenge(t *testing.T) {
	a := NewAdminAPI(nil)
	a.Orders = &fakeOrderManager{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(`{"names":["example.com"],"challenge":"tls-alpn-01"}`))
	req.Header.Set("Content-Type", "application/json")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestAdminCreateOrderDefaultsAndNormalizesEnums(t *testing.T) {
	manager := &fakeOrderManager{}
	a := NewAdminAPI(nil)
	a.Orders = manager

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(`{"names":["example.com"]}`))
	req.Header.Set("Content-Type", "application/json")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("defaults: status = %d body=%s", rec.Code, rec.Body.String())
	}
	if manager.created.ChallengeType != protocol.ChallengeDNS01 || manager.created.Trigger != model.OrderTriggerManual {
		t.Fatalf("defaults = %+v, want dns-01/manual", manager.created)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/admin/orders",
		strings.NewReader(`{"names":["example.com"],"challenge":" HTTP-01 ","trigger":"ARI"}`))
	req.Header.Set("Content-Type", "application/json")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("normalize: status = %d body=%s", rec.Code, rec.Body.String())
	}
	if manager.created.ChallengeType != protocol.ChallengeHTTP01 || manager.created.Trigger != model.OrderTriggerARI {
		t.Fatalf("normalize = %+v, want http-01/ari", manager.created)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/admin/orders",
		strings.NewReader(`{"names":["example.com"],"trigger":"cron"}`))
	req.Header.Set("Content-Type", "application/json")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad trigger: status = %d, want 400", rec.Code)
	}
	assertErrorCode(t, rec.Body.Bytes(), "bad_request")
}

func TestAdminACMEUnavailableExplainsConfig(t *testing.T) {
	a := NewAdminAPI(nil)
	tests := []struct {
		name string
		path string
	}{
		{"create order", "/v1/admin/orders"},
		{"continue order", "/v1/admin/orders/ord_1/continue"},
		{"renew certificate", "/v1/admin/certificates/cert_1/renew"},
		{"revoke certificate", "/v1/admin/certificates/cert_1/revoke"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			a.Routes().ServeHTTP(rec, req)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
			}
			if body := rec.Body.String(); !strings.Contains(body, "acme.cas") {
				t.Fatalf("body does not explain how to enable ACME: %s", body)
			}
		})
	}
}

func TestAdminContinueOrder(t *testing.T) {
	manager := &fakeOrderManager{}
	a := NewAdminAPI(nil)
	a.Orders = manager
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders/ord_1/continue", nil)
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if manager.continued != "ord_1" {
		t.Fatalf("continued = %q", manager.continued)
	}
}

func TestAdminRenewCertificate(t *testing.T) {
	manager := &fakeRenewalManager{}
	a := NewAdminAPI(nil)
	a.Renewals = manager
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/certificates/cert_1/renew", nil)
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if manager.certID != "cert_1" || manager.trigger != model.RenewalTriggerManual {
		t.Fatalf("schedule = %+v", manager)
	}
}

type fakeEnrollIssuer struct{}

func (fakeEnrollIssuer) NewOpaqueToken(_, _, _ string, _ time.Duration) (string, []byte, error) {
	return "enroll-token", []byte("enroll-hash"), nil
}

// TestAdminResponsesUseEmptyArraysForMissingGrants guards the OpenAPI array
// contract: agents with no grants must serialize `grants: []`, never null.
func TestAdminResponsesUseEmptyArraysForMissingGrants(t *testing.T) {
	st := openAdminTestStore(t)
	seedAdminAgent(t, st)
	a := NewAdminAPI(st)
	a.SetTokens(fakeEnrollIssuer{}, time.Hour)

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/admin/agents", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list agents status = %d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Agents []struct {
			Grants []string `json:"grants"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode agents: %v\n%s", err, rec.Body.String())
	}
	if len(list.Agents) == 0 {
		t.Fatal("list agents returned no agents")
	}
	for _, agent := range list.Agents {
		if agent.Grants == nil {
			t.Fatalf("agent grants serialized as null: %s", rec.Body.String())
		}
	}

	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/agents", `{"name":"no-grants"}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Grants []string `json:"grants"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created agent: %v\n%s", err, rec.Body.String())
	}
	if created.Grants == nil {
		t.Fatalf("created agent grants serialized as null: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/agents/agt_audit/grants", `{"grants":[]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("clear grants status = %d body=%s", rec.Code, rec.Body.String())
	}
	var cleared struct {
		Grants []string `json:"grants"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("decode cleared grants: %v\n%s", err, rec.Body.String())
	}
	if cleared.Grants == nil {
		t.Fatalf("cleared grants serialized as null: %s", rec.Body.String())
	}
}
