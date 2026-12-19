package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/pkg/protocol"
)

func TestRouterFallbackErrorsUseErrorEnvelope(t *testing.T) {
	admin := NewAdminAPI(nil).Routes()
	agent := NewAgentAPI(nil, nil, nil, nil).Routes()

	cases := []struct {
		name        string
		handler     http.Handler
		method      string
		path        string
		wantStatus  int
		wantCode    protocol.ErrorCode
		wantMessage string
		wantAllow   string
	}{
		{
			name:        "admin unknown path",
			handler:     admin,
			method:      http.MethodGet,
			path:        "/v1/admin/does-not-exist",
			wantStatus:  http.StatusNotFound,
			wantCode:    protocol.CodeNotFound,
			wantMessage: "not found",
		},
		{
			name:        "admin wrong method",
			handler:     admin,
			method:      http.MethodDelete,
			path:        "/v1/admin/status",
			wantStatus:  http.StatusMethodNotAllowed,
			wantCode:    protocol.CodeMethodNotAllowed,
			wantMessage: "method not allowed",
			wantAllow:   http.MethodGet,
		},
		{
			name:        "agent unknown path",
			handler:     agent,
			method:      http.MethodPost,
			path:        "/v1/agent/does-not-exist",
			wantStatus:  http.StatusNotFound,
			wantCode:    protocol.CodeNotFound,
			wantMessage: "not found",
		},
		{
			name:        "agent wrong method",
			handler:     agent,
			method:      http.MethodGet,
			path:        "/v1/agent/enroll",
			wantStatus:  http.StatusMethodNotAllowed,
			wantCode:    protocol.CodeMethodNotAllowed,
			wantMessage: "method not allowed",
			wantAllow:   http.MethodPost,
		},
		{
			name:        "agent wrong method without auth",
			handler:     agent,
			method:      http.MethodDelete,
			path:        "/v1/agent/reports",
			wantStatus:  http.StatusMethodNotAllowed,
			wantCode:    protocol.CodeMethodNotAllowed,
			wantMessage: "method not allowed",
			wantAllow:   http.MethodPost,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("X-Request-ID", "req-fallback")
			tc.handler.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d body=%s, want %d", rec.Code, rec.Body.String(), tc.wantStatus)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Fatalf("Content-Type = %q, want application/json", ct)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if tc.wantAllow != "" && !strings.Contains(rec.Header().Get("Allow"), tc.wantAllow) {
				t.Fatalf("Allow = %q, want it to contain %q", rec.Header().Get("Allow"), tc.wantAllow)
			}
			var env errorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode ErrorEnvelope: %v\n%s", err, rec.Body.String())
			}
			if env.Error.Code != tc.wantCode {
				t.Fatalf("error.code = %q, want %q", env.Error.Code, tc.wantCode)
			}
			if env.Error.Message != tc.wantMessage {
				t.Fatalf("error.message = %q, want %q", env.Error.Message, tc.wantMessage)
			}
			if env.Error.RequestID != "req-fallback" {
				t.Fatalf("error.request_id = %q, want req-fallback", env.Error.RequestID)
			}
		})
	}
}
