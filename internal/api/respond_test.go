package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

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
