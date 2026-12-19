package adminclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func startTestServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cwadm-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "admin.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return socket
}

func TestClientGetPostAndActorHeader(t *testing.T) {
	var gotMethod, gotPath, gotActor, gotBody string
	socket := startTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.RequestURI()
		gotActor = r.Header.Get("X-Admin-Actor")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	client := New(socket)
	client.Actor = "alice"

	var out struct {
		OK bool `json:"ok"`
	}
	if err := client.Get(context.Background(), "/v1/admin/domains?x=1", &out); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !out.OK || gotMethod != http.MethodGet || gotPath != "/v1/admin/domains?x=1" || gotActor != "alice" || gotBody != "" {
		t.Fatalf("request method=%q path=%q actor=%q body=%q out=%+v", gotMethod, gotPath, gotActor, gotBody, out)
	}

	if err := client.Post(context.Background(), "/v1/admin/domains", map[string]string{"name": "example.com"}, &out); err != nil {
		t.Fatalf("Post: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/v1/admin/domains" || !strings.Contains(gotBody, `"example.com"`) {
		t.Fatalf("post method=%q path=%q body=%q", gotMethod, gotPath, gotBody)
	}
}

func TestClientDecodesAPIError(t *testing.T) {
	socket := startTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"internal","message":"master key is not configured","request_id":"req_1"}}`))
	}))
	err := New(socket).Get(context.Background(), "/v1/admin/providers", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusServiceUnavailable || apiErr.Code != "internal" || apiErr.Message != "master key is not configured" || apiErr.RequestID != "req_1" {
		t.Fatalf("APIError = %+v", apiErr)
	}
	if !strings.Contains(apiErr.Error(), "503") || !strings.Contains(apiErr.Error(), "internal") {
		t.Fatalf("APIError.Error() = %q", apiErr.Error())
	}
}

func TestClientNoContentAndBadJSON(t *testing.T) {
	socket := startTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/no-content":
			w.WriteHeader(http.StatusNoContent)
		case "/bad-json":
			_, _ = w.Write([]byte(`{nope`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("plain failure"))
		}
	}))
	client := New(socket)
	if err := client.Post(context.Background(), "/no-content", map[string]bool{"cancel": true}, nil); err != nil {
		t.Fatalf("no-content: %v", err)
	}
	var out map[string]any
	if err := client.Get(context.Background(), "/bad-json", &out); err == nil || !strings.Contains(err.Error(), "decode response") {
		t.Fatalf("bad JSON error = %v", err)
	}
	err := client.Get(context.Background(), "/plain", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || apiErr.Message != "plain failure" {
		t.Fatalf("plain error = %v", err)
	}
}

func TestClientDefaultsAndMissingSocket(t *testing.T) {
	if New("").SocketPath != DefaultSocketPath {
		t.Fatalf("New(\"\") socket = %q", New("").SocketPath)
	}
	client := New(filepath.Join(t.TempDir(), "missing.sock"))
	err := client.Get(context.Background(), "/v1/admin/status", nil)
	if err == nil || !strings.Contains(err.Error(), "admin socket") {
		t.Fatalf("missing socket error = %v", err)
	}
}
