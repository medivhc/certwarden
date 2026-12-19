package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type panicReader struct{}

func (panicReader) Read([]byte) (int, error) {
	panic("request body should not be read after Content-Length rejection")
}

func TestDecodeJSONEnforcesBodySizeLimit(t *testing.T) {
	const prefix = `{"x":"`
	const suffix = `"}`
	exact := prefix + strings.Repeat("a", maxJSONBody-len(prefix)-len(suffix)) + suffix
	if len(exact) != maxJSONBody {
		t.Fatalf("test fixture length = %d, want %d", len(exact), maxJSONBody)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(exact))
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		X string `json:"x"`
	}
	if err := decodeJSON(req, &out); err != nil {
		t.Fatalf("decodeJSON at exact limit: %v", err)
	}
	if len(out.X) != maxJSONBody-len(prefix)-len(suffix) {
		t.Fatalf("decoded field length = %d", len(out.X))
	}

	over := exact + " "
	req = httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(over))
	req.Header.Set("Content-Type", "application/json")
	if err := decodeJSON(req, &out); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("decodeJSON over limit error = %v, want too large", err)
	}

	// Chunked/unknown-length bodies still hit the bounded read path.
	req = httptest.NewRequest(http.MethodPost, "/v1/admin/orders", strings.NewReader(over))
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = -1
	if err := decodeJSON(req, &out); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("decodeJSON chunked over limit error = %v, want too large", err)
	}

	// A declared Content-Length over the limit is rejected before any read.
	req = &http.Request{
		Method:        http.MethodPost,
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(panicReader{}),
		ContentLength: maxJSONBody + 1,
	}
	if err := decodeJSON(req, &out); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("decodeJSON declared over limit error = %v, want too large", err)
	}
}
