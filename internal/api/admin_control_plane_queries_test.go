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
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func TestAdminListProvidersAndDomains(t *testing.T) {
	st := openAdminTestStore(t)
	a := NewAdminAPI(st)
	a.MasterKey = controlPlaneMasterKey(t)

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/providers",
		`{"name":"cf","kind":"cloudflare","zone":"example.com","timeout":"5s","api_token":"super-secret-token"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("seed provider status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/domains",
		`{"name":"api.example.com","zone":"example.com","dns_provider":"cf","notes":"edge"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("seed domain status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodGet, "/v1/admin/providers", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("list providers status = %d body=%s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); strings.Contains(body, "super-secret-token") || strings.Contains(body, "api_token") {
		t.Fatalf("provider list leaks credentials: %s", body)
	}
	var providerList dnsProviderList
	if err := json.Unmarshal(rec.Body.Bytes(), &providerList); err != nil {
		t.Fatalf("decode provider list: %v\n%s", err, rec.Body.String())
	}
	if len(providerList.Providers) != 1 {
		t.Fatalf("providers = %+v, want 1", providerList.Providers)
	}
	if got := providerList.Providers[0]; got.Name != "cf" || got.Kind != "cloudflare" || got.Zone != "example.com" || got.Timeout != "5s" {
		t.Fatalf("provider = %+v", got)
	}

	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodGet, "/v1/admin/domains", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("list domains status = %d body=%s", rec.Code, rec.Body.String())
	}
	var domainList domainList
	if err := json.Unmarshal(rec.Body.Bytes(), &domainList); err != nil {
		t.Fatalf("decode domain list: %v\n%s", err, rec.Body.String())
	}
	if len(domainList.Domains) != 1 {
		t.Fatalf("domains = %+v, want 1", domainList.Domains)
	}
	if got := domainList.Domains[0]; got.Name != "api.example.com" || got.Zone != "example.com" || got.DNSProvider != "cf" || got.Notes != "edge" {
		t.Fatalf("domain = %+v", got)
	}

	a.MasterKey = nil
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodGet, "/v1/admin/providers", ""))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("providers without master key status = %d, want 503", rec.Code)
	}
}

func TestAdminListProvidersAndDomainsEmptyArrays(t *testing.T) {
	st := openAdminTestStore(t)
	a := NewAdminAPI(st)
	a.MasterKey = controlPlaneMasterKey(t)

	for _, path := range []string{"/v1/admin/providers", "/v1/admin/domains", "/v1/admin/certificates"} {
		rec := httptest.NewRecorder()
		a.Routes().ServeHTTP(rec, adminRequest(http.MethodGet, path, ""))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d body=%s", path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if strings.Contains(body, "null") {
			t.Fatalf("%s returned null array: %s", path, body)
		}
	}
}

func TestAdminGetOrder(t *testing.T) {
	st := openAdminTestStore(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	account := &model.ACMEAccount{
		ID:                "acct_1",
		CAName:            "letsencrypt",
		DirectoryURL:      "https://acme.example/directory",
		Email:             "ops@example.com",
		AccountKeyEncPath: "/data/acme/key.pem.enc",
		KID:               "kid",
		Status:            "active",
		CreatedAt:         now,
	}
	if err := st.CreateAccount(context.Background(), account); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	order := &model.Order{
		ID:             "ord_query",
		AccountID:      "acct_1",
		Domains:        []string{"example.com", "*.example.com"},
		ChallengeType:  protocol.ChallengeDNS01,
		Status:         model.OrderAwaitingDNS,
		Error:          "",
		Attempts:       2,
		IdempotencyKey: "idem-1",
		Trigger:        model.OrderTriggerManual,
		CreatedAt:      now,
		UpdatedAt:      now.Add(time.Minute),
	}
	if err := st.CreateOrder(context.Background(), order); err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	a := NewAdminAPI(st)

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodGet, "/v1/admin/orders/"+order.ID, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("get order status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got adminOrder
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode order: %v\n%s", err, rec.Body.String())
	}
	if got.ID != order.ID || got.AccountID != "acct_1" || got.Status != model.OrderAwaitingDNS ||
		got.ChallengeType != protocol.ChallengeDNS01 || got.Trigger != model.OrderTriggerManual ||
		got.Attempts != 2 || got.IdempotencyKey != "idem-1" || len(got.Names) != 2 {
		t.Fatalf("order = %+v", got)
	}

	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodGet, "/v1/admin/orders/ord_missing", ""))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing order status = %d body=%s", rec.Code, rec.Body.String())
	}
	assertErrorCode(t, rec.Body.Bytes(), "not_found")
}

func seedQueryCertificate(t *testing.T, st *store.SQLiteStore, id string, now, notAfter time.Time) *model.Certificate {
	t.Helper()
	cert, err := st.SaveCertificateVersion(context.Background(), store.CertificateVersionInput{
		Certificate: &model.Certificate{
			ID:                id,
			PrimaryDomain:     id + ".example.com",
			KeyType:           protocol.KeyTypeECDSAP256,
			Issuer:            "Test CA",
			Serial:            id,
			FingerprintSHA256: "fp-" + id,
			NotBefore:         now.Add(-24 * time.Hour),
			NotAfter:          notAfter,
			Status:            model.CertificateActive,
			CreatedAt:         now,
			UpdatedAt:         now,
		},
		Names: []string{id + ".example.com"},
		Version: &model.CertificateVersion{
			CertificateID:     id,
			Version:           1,
			CertPEMPath:       "/data/certs/" + id + "/cert.pem",
			ChainPEMPath:      "/data/certs/" + id + "/chain.pem",
			FullchainPEMPath:  "/data/certs/" + id + "/fullchain.pem",
			PrivKeyEncPath:    "/data/certs/" + id + "/privkey.pem.enc",
			KeyWrap:           "aes-256-gcm:v1",
			Serial:            id,
			FingerprintSHA256: "fp-" + id,
			NotBefore:         now.Add(-24 * time.Hour),
			NotAfter:          notAfter,
			IssuedAt:          now,
			CreatedAt:         now,
		},
	})
	if err != nil {
		t.Fatalf("SaveCertificateVersion: %v", err)
	}
	return cert
}

func TestAdminListCertificatesExpiringFilter(t *testing.T) {
	st := openAdminTestStore(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	seedQueryCertificate(t, st, "cert_fresh", now, now.Add(10*24*time.Hour))
	seedQueryCertificate(t, st, "cert_far", now, now.Add(60*24*time.Hour))
	revoked := seedQueryCertificate(t, st, "cert_revoked", now, now.Add(5*24*time.Hour))
	revokedAt := now.Add(-time.Hour)
	if err := st.SetCertificateStatus(context.Background(), revoked.ID, model.CertificateRevoked, &revokedAt); err != nil {
		t.Fatalf("SetCertificateStatus: %v", err)
	}
	a := NewAdminAPI(st)
	a.Now = func() time.Time { return now }

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodGet, "/v1/admin/certificates", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("list all status = %d body=%s", rec.Code, rec.Body.String())
	}
	var all adminCertificateList
	if err := json.Unmarshal(rec.Body.Bytes(), &all); err != nil {
		t.Fatalf("decode certificates: %v\n%s", err, rec.Body.String())
	}
	if len(all.Certificates) != 3 {
		t.Fatalf("all certificates = %d, want 3: %+v", len(all.Certificates), all.Certificates)
	}

	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodGet, "/v1/admin/certificates?expiring=30d", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("expiring 30d status = %d body=%s", rec.Code, rec.Body.String())
	}
	var expiring adminCertificateList
	if err := json.Unmarshal(rec.Body.Bytes(), &expiring); err != nil {
		t.Fatalf("decode expiring certificates: %v\n%s", err, rec.Body.String())
	}
	if len(expiring.Certificates) != 1 || expiring.Certificates[0].ID != "cert_fresh" {
		t.Fatalf("expiring 30d = %+v, want only cert_fresh", expiring.Certificates)
	}
	if expiring.Certificates[0].CurrentVersion != 1 || expiring.Certificates[0].FingerprintSHA256 != "fp-cert_fresh" {
		t.Fatalf("expiring certificate = %+v", expiring.Certificates[0])
	}
	for _, field := range []string{"privkey", "fullchain", "cert_pem"} {
		if strings.Contains(strings.ToLower(rec.Body.String()), field) {
			t.Fatalf("certificate list leaked %q: %s", field, rec.Body.String())
		}
	}

	for _, raw := range []string{"nope", "0d", "-5d", "0s", "NaNd", "Inf", "1e30d", "30"} {
		rec = httptest.NewRecorder()
		a.Routes().ServeHTTP(rec, adminRequest(http.MethodGet, "/v1/admin/certificates?expiring="+raw, ""))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expiring=%q status = %d, want 400; body=%s", raw, rec.Code, rec.Body.String())
		}
	}
}
