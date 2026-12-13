package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

func openAdminTestStore(t *testing.T) *store.SQLiteStore {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return st
}

func seedAdminAgent(t *testing.T, st *store.SQLiteStore) *model.Agent {
	t.Helper()
	agent := &model.Agent{
		ID:                  "agt_audit",
		Name:                "audit-node",
		SigningPublicKey:    "sign",
		EncryptionPublicKey: "enc",
		Status:              model.AgentActive,
		CreatedAt:           time.Now().UTC(),
	}
	if err := st.CreateAgent(context.Background(), agent); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	return agent
}

func adminRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Actor", "alice")
	req.Header.Set("X-Request-ID", "req-audit")
	return req
}

func TestAdminMutationsWriteAuditEntries(t *testing.T) {
	st := openAdminTestStore(t)
	agent := seedAdminAgent(t, st)
	a := NewAdminAPI(st)

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/agents/"+agent.ID+"/grants", `{"grants":["example.com","*.example.com"]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("grants status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/agents/"+agent.ID+"/revoke", ""))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke status = %d body=%s", rec.Code, rec.Body.String())
	}

	entries, err := st.ListAudit(context.Background(), store.AuditFilter{Target: agent.ID})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("audit entries = %d, want 2: %+v", len(entries), entries)
	}
	actions := map[string]*model.AuditEntry{}
	for _, entry := range entries {
		actions[entry.Action] = entry
		if entry.Actor != "alice" || entry.RequestID != "req-audit" {
			t.Fatalf("entry metadata = %+v", entry)
		}
		if !strings.Contains(entry.DetailJSON, "example.com") && entry.Action == "agent.grants" {
			t.Fatalf("grant detail = %s", entry.DetailJSON)
		}
	}
	if actions["agent.grants"] == nil || actions["agent.revoke"] == nil {
		t.Fatalf("missing audit actions: %+v", actions)
	}
}

func TestAdminAuditQueryAndValidation(t *testing.T) {
	st := openAdminTestStore(t)
	a := NewAdminAPI(st)
	agent := seedAdminAgent(t, st)
	now := time.Now().UTC()
	if err := st.RecordAudit(context.Background(), &model.AuditEntry{
		At: now, Actor: "bob", Action: "agent.create", Target: agent.ID, DetailJSON: `{"name":"audit-node"}`,
	}); err != nil {
		t.Fatalf("RecordAudit: %v", err)
	}

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/admin/audit?action=agent.create&actor=bob", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("audit status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"count":1`) || !strings.Contains(body, `"action":"agent.create"`) {
		t.Fatalf("audit body = %s", body)
	}

	for _, path := range []string{
		"/v1/admin/audit?since=not-a-time",
		"/v1/admin/audit?until=2026-13-99",
		"/v1/admin/audit?limit=0",
		"/v1/admin/audit?limit=1001",
	} {
		rec := httptest.NewRecorder()
		a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400 body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestAdminAuditEmptyResultReturnsArray(t *testing.T) {
	st := openAdminTestStore(t)
	a := NewAdminAPI(st)

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/admin/audit", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("audit status = %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"entries":null`) {
		t.Fatalf("empty audit response emitted null entries: %s", rec.Body.String())
	}
	var resp struct {
		Entries []*model.AuditEntry `json:"entries"`
		Count   int                 `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode audit response: %v\n%s", err, rec.Body.String())
	}
	if resp.Count != 0 || resp.Entries == nil || len(resp.Entries) != 0 {
		t.Fatalf("empty audit response = %+v, want count=0 entries=[]", resp)
	}
}

func TestAdminOrderAndRenewalAuditWithNilOptionalManagers(t *testing.T) {
	st := openAdminTestStore(t)
	a := NewAdminAPI(st)
	a.Orders = &fakeOrderManager{}
	a.Renewals = &fakeRenewalManager{}

	rec := httptest.NewRecorder()
	body := `{"names":["example.com"],"challenge":"http-01"}`
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/orders", body))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("order status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/certificates/cert_1/renew", ""))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("renew status = %d body=%s", rec.Code, rec.Body.String())
	}

	entries, err := st.ListAudit(context.Background(), store.AuditFilter{})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	actions := map[string]bool{}
	for _, entry := range entries {
		actions[entry.Action] = true
	}
	if !actions["order.create"] || !actions["certificate.renew"] {
		t.Fatalf("missing audit actions: %+v", actions)
	}
}

func TestAdminAuditSkippedWithoutStore(t *testing.T) {
	a := NewAdminAPI(nil)
	a.Orders = &fakeOrderManager{}
	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/orders", `{"names":["example.com"]}`))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("order status = %d body=%s", rec.Code, rec.Body.String())
	}
}
