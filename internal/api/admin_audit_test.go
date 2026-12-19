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

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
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

type fakeCertificateRevoker struct {
	calls  int
	certID string
	reason acme.RevocationReason
	err    error
}

func (f *fakeCertificateRevoker) Revoke(_ context.Context, cert *model.Certificate, reason acme.RevocationReason) error {
	f.calls++
	if cert != nil {
		f.certID = cert.ID
	}
	f.reason = reason
	return f.err
}

func seedAdminCertificate(t *testing.T, st *store.SQLiteStore, certID string) *model.Certificate {
	t.Helper()
	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	cert, err := st.SaveCertificateVersion(context.Background(), store.CertificateVersionInput{
		Certificate: &model.Certificate{
			ID:                certID,
			PrimaryDomain:     "audit.example.com",
			KeyType:           protocol.KeyTypeECDSAP256,
			Issuer:            "Test CA",
			Serial:            certID,
			FingerprintSHA256: certID,
			NotBefore:         now,
			NotAfter:          now.Add(90 * 24 * time.Hour),
			Status:            model.CertificateActive,
			CreatedAt:         now,
			UpdatedAt:         now,
		},
		Names: []string{"audit.example.com"},
		Version: &model.CertificateVersion{
			CertificateID:     certID,
			Version:           1,
			CertPEMPath:       "/data/certs/" + certID + "/cert.pem",
			ChainPEMPath:      "/data/certs/" + certID + "/chain.pem",
			FullchainPEMPath:  "/data/certs/" + certID + "/fullchain.pem",
			PrivKeyEncPath:    "/data/certs/" + certID + "/privkey.pem.enc",
			KeyWrap:           "aes-256-gcm:v1",
			Serial:            certID,
			FingerprintSHA256: certID,
			NotBefore:         now,
			NotAfter:          now.Add(90 * 24 * time.Hour),
			IssuedAt:          now,
			CreatedAt:         now,
		},
	})
	if err != nil {
		t.Fatalf("SaveCertificateVersion: %v", err)
	}
	return cert
}

func TestAdminCreateAgentWritesAuditEntry(t *testing.T) {
	st := openAdminTestStore(t)
	a := NewAdminAPI(st)
	a.SetTokens(fakeEnrollIssuer{}, time.Hour)

	rec := httptest.NewRecorder()
	body := `{"name":" audit-created ","grants":["Example.COM","example.com",""]}`
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/agents", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create agent status = %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		AgentID string   `json:"agent_id"`
		Name    string   `json:"name"`
		Grants  []string `json:"grants"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create agent: %v\n%s", err, rec.Body.String())
	}
	if created.AgentID == "" || created.Name != "audit-created" {
		t.Fatalf("created agent = %+v", created)
	}

	entries, err := st.ListAudit(context.Background(), store.AuditFilter{Action: "agent.create"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("agent.create audit entries = %d, want 1: %+v", len(entries), entries)
	}
	entry := entries[0]
	if entry.Target != created.AgentID || entry.Actor != "alice" || entry.RequestID != "req-audit" {
		t.Fatalf("entry metadata = %+v, want target=%s actor=alice request=req-audit", entry, created.AgentID)
	}
	var detail struct {
		Name   string   `json:"name"`
		Grants []string `json:"grants"`
	}
	if err := json.Unmarshal([]byte(entry.DetailJSON), &detail); err != nil {
		t.Fatalf("decode agent.create detail %q: %v", entry.DetailJSON, err)
	}
	if detail.Name != "audit-created" || len(detail.Grants) != 1 || detail.Grants[0] != "example.com" {
		t.Fatalf("agent.create detail = %+v, want normalized name+grants", detail)
	}
}

func TestAdminContinueAndCancelOrderWriteDistinctAuditEntries(t *testing.T) {
	st := openAdminTestStore(t)
	manager := &fakeOrderManager{}
	a := NewAdminAPI(st)
	a.Orders = manager

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/orders/ord_audit/continue", ""))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("continue order status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/orders/ord_audit/continue", `{"cancel":true}`))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("cancel order status = %d body=%s", rec.Code, rec.Body.String())
	}
	if manager.continued != "ord_audit" || manager.canceled != "ord_audit" {
		t.Fatalf("order manager continued=%q canceled=%q", manager.continued, manager.canceled)
	}

	entries, err := st.ListAudit(context.Background(), store.AuditFilter{Target: "ord_audit"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("order audit entries = %d, want 2: %+v", len(entries), entries)
	}
	byAction := map[string]*model.AuditEntry{}
	for _, entry := range entries {
		byAction[entry.Action] = entry
		if entry.Actor != "alice" || entry.RequestID != "req-audit" || entry.DetailJSON != "{}" {
			t.Errorf("entry = %+v, want actor=alice request=req-audit detail={}", entry)
		}
	}
	for _, action := range []string{"order.continue", "order.cancel"} {
		if byAction[action] == nil {
			t.Errorf("missing %s audit entry: %+v", action, byAction)
		}
	}
}

func TestAdminRevokeCertificateWritesAuditEntry(t *testing.T) {
	st := openAdminTestStore(t)
	cert := seedAdminCertificate(t, st, "cert_audit")
	revoker := &fakeCertificateRevoker{}
	a := NewAdminAPI(st)
	a.Issuer = revoker

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/certificates/"+cert.ID+"/revoke", `{"reason":1}`))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke status = %d body=%s", rec.Code, rec.Body.String())
	}
	if revoker.calls != 1 || revoker.certID != cert.ID || revoker.reason != acme.RevocationKeyCompromise {
		t.Fatalf("revoker = %+v, want cert=%s reason=keyCompromise", revoker, cert.ID)
	}
	updated, err := st.GetCertificate(context.Background(), cert.ID)
	if err != nil {
		t.Fatalf("GetCertificate: %v", err)
	}
	if updated.Status != model.CertificateRevoked || updated.RevokedAt == nil {
		t.Fatalf("updated certificate = %+v, want revoked with timestamp", updated)
	}

	entries, err := st.ListAudit(context.Background(), store.AuditFilter{Action: "certificate.revoke"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("certificate.revoke entries = %d, want 1: %+v", len(entries), entries)
	}
	entry := entries[0]
	if entry.Target != cert.ID || entry.Actor != "alice" || entry.RequestID != "req-audit" {
		t.Fatalf("entry metadata = %+v", entry)
	}
	if !strings.Contains(entry.DetailJSON, `"reason":1`) {
		t.Fatalf("certificate.revoke detail = %s, want reason=1", entry.DetailJSON)
	}
}
