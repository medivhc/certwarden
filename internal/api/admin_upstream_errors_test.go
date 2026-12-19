package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type failingRenewalManager struct{ err error }

func (f *failingRenewalManager) Schedule(context.Context, string, model.RenewalTrigger, time.Time) (*model.Renewal, error) {
	return nil, f.err
}

func assertAdminErrorCode(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode protocol.ErrorCode) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v\n%s", err, rec.Body.String())
	}
	if env.Error.Code != wantCode {
		t.Fatalf("error code = %q, want %q", env.Error.Code, wantCode)
	}
}

func TestAdminCreateAndContinueOrderMapUpstreamErrors(t *testing.T) {
	caErr := fmt.Errorf("issue: %w: primary", acme.ErrCAUnavailable)
	dnsErr := fmt.Errorf("resolve provider: %w", dns.ErrProviderNotFound)
	for _, tc := range []struct {
		name string
		err  error
		code protocol.ErrorCode
	}{
		{"ca unavailable", caErr, protocol.CodeCAUnavailable},
		{"dns unavailable", dnsErr, protocol.CodeDNSUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewAdminAPI(nil)
			a.Orders = &fakeOrderManager{err: tc.err}

			rec := httptest.NewRecorder()
			a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/orders", `{"names":["example.com"]}`))
			assertAdminErrorCode(t, rec, http.StatusServiceUnavailable, tc.code)

			rec = httptest.NewRecorder()
			a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/orders/ord_1/continue", `{}`))
			assertAdminErrorCode(t, rec, http.StatusServiceUnavailable, tc.code)
		})
	}
}

func TestAdminRenewAndRevokeMapUpstreamErrors(t *testing.T) {
	caErr := fmt.Errorf("revoke: %w", acme.ErrCAUnavailable)
	dnsErr := fmt.Errorf("schedule: %w: cf", dns.ErrProviderNotFound)

	st := openAdminTestStore(t)
	a := NewAdminAPI(st)
	a.Renewals = &failingRenewalManager{err: dnsErr}
	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/certificates/cert_1/renew", ""))
	assertAdminErrorCode(t, rec, http.StatusServiceUnavailable, protocol.CodeDNSUnavailable)

	cert := seedAdminCertificate(t, st, "cert_upstream")
	a.Issuer = &fakeCertificateRevoker{err: caErr}
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/certificates/"+cert.ID+"/revoke", `{"reason":1}`))
	assertAdminErrorCode(t, rec, http.StatusServiceUnavailable, protocol.CodeCAUnavailable)
}
