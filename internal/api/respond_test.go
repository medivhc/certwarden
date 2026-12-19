package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// TestWriteServiceErrorInternalUsesInternalCode keeps the 500 envelope aligned
// with docs/openapi.yaml. Before the contract audit the default branch labelled
// an unexpected server failure as bad_request, which misled clients into
// blaming their own payload.
func TestWriteServiceErrorInternalUsesInternalCode(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/admin/status", nil)
	writeServiceError(rec, req, errors.New("database exploded"))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v\n%s", err, rec.Body.String())
	}
	if env.Error.Code != protocol.CodeInternal {
		t.Fatalf("error code = %q, want %q", env.Error.Code, protocol.CodeInternal)
	}
	if env.Error.Message == "" {
		t.Fatal("error message is empty")
	}
}

func TestWriteServiceErrorMapsUpstreamAvailability(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code protocol.ErrorCode
	}{
		{
			name: "ca unavailable wrapped",
			err:  fmt.Errorf("issue: %w: primary", acme.ErrCAUnavailable),
			code: protocol.CodeCAUnavailable,
		},
		{
			name: "dns provider missing wrapped",
			err:  fmt.Errorf("resolve provider: %w", dns.ErrProviderNotFound),
			code: protocol.CodeDNSUnavailable,
		},
		{
			name: "generic wrapped stays internal",
			err:  fmt.Errorf("other: %w", errors.New("upstream exploded")),
			code: protocol.CodeInternal,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", nil)
			writeServiceError(rec, req, tc.err)
			wantStatus := http.StatusServiceUnavailable
			if tc.code == protocol.CodeInternal {
				wantStatus = http.StatusInternalServerError
			}
			if rec.Code != wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, wantStatus)
			}
			var env errorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode error envelope: %v\n%s", err, rec.Body.String())
			}
			if env.Error.Code != tc.code {
				t.Fatalf("code = %q, want %q", env.Error.Code, tc.code)
			}
			if env.Error.Message == "" {
				t.Fatal("error message is empty")
			}
		})
	}
}
