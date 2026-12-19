package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/medivhc/certwarden/internal/adminclient"
)

type cliRequest struct {
	Method string
	URI    string
	Actor  string
	Body   map[string]any
}

type cliFixtureServer struct {
	mu       sync.Mutex
	requests []cliRequest
	socket   string
}

func startCLIFixture(t *testing.T) *cliFixtureServer {
	t.Helper()
	dir, err := os.MkdirTemp("", "cwcli-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "admin.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	f := &cliFixtureServer{socket: socket}
	srv := &http.Server{Handler: http.HandlerFunc(f.serve)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return f
}

func (f *cliFixtureServer) take() cliRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return cliRequest{}
	}
	req := f.requests[len(f.requests)-1]
	f.requests = f.requests[:len(f.requests)-1]
	return req
}

func (f *cliFixtureServer) serve(w http.ResponseWriter, r *http.Request) {
	rec := cliRequest{Method: r.Method, URI: r.URL.RequestURI(), Actor: r.Header.Get("X-Admin-Actor")}
	if r.Body != nil && r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&rec.Body)
	}
	f.mu.Lock()
	f.requests = append(f.requests, rec)
	f.mu.Unlock()

	now := "2026-12-19T12:00:00Z"
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/admin/providers":
		_, _ = w.Write([]byte(`{"providers":[{"name":"cf","kind":"cloudflare","zone":"example.com","timeout":"5s","created_at":"` + now + `","updated_at":"` + now + `"}]}`))
	case "POST /v1/admin/providers":
		_, _ = w.Write([]byte(`{"name":"cf","kind":"cloudflare","zone":"example.com","timeout":"5s","created_at":"` + now + `","updated_at":"` + now + `"}`))
	case "GET /v1/admin/domains":
		_, _ = w.Write([]byte(`{"domains":[{"name":"api.example.com","zone":"example.com","dns_provider":"cf","notes":"edge","created_at":"` + now + `"}]}`))
	case "POST /v1/admin/domains":
		_, _ = w.Write([]byte(`{"name":"api.example.com","zone":"example.com","dns_provider":"cf","notes":"edge","created_at":"` + now + `"}`))
	case "GET /v1/admin/agents":
		_, _ = w.Write([]byte(`{"agents":[{"id":"agt_1","name":"edge","status":"active","version":"1.0","created_at":"` + now + `","grants":["api.example.com"]}]}`))
	case "POST /v1/admin/agents":
		_, _ = w.Write([]byte(`{"agent_id":"agt_1","name":"edge","enroll_token":"enr_secret","enroll_expires_at":"` + now + `","grants":["api.example.com"]}`))
	case "POST /v1/admin/agents/agt_1/grants":
		_, _ = w.Write([]byte(`{"agent_id":"agt_1","grants":["api.example.com","www.example.com"]}`))
	case "POST /v1/admin/agents/agt_1/revoke":
		w.WriteHeader(http.StatusNoContent)
	case "POST /v1/admin/orders":
		_, _ = w.Write([]byte(`{"order_id":"ord_1","status":"awaiting_dns","names":["api.example.com"],"challenge_type":"dns-01","trigger":"manual"}`))
	case "GET /v1/admin/orders/ord_1":
		_, _ = w.Write([]byte(`{"id":"ord_1","account_id":"acct_1","names":["api.example.com"],"challenge_type":"dns-01","status":"awaiting_dns","error":"","attempts":1,"idempotency_key":"idem-1","trigger":"manual","created_at":"` + now + `","updated_at":"` + now + `"}`))
	case "POST /v1/admin/orders/ord_1/continue":
		w.WriteHeader(http.StatusNoContent)
	case "GET /v1/admin/certificates":
		_, _ = w.Write([]byte(`{"certificates":[{"id":"cert_1","primary_domain":"api.example.com","key_type":"ecdsa-p256","issuer":"Test CA","serial":"01","fingerprint_sha256":"fp","not_before":"2026-12-01T00:00:00Z","not_after":"2026-12-29T00:00:00Z","status":"active","current_version":2,"order_id":"ord_1","created_at":"` + now + `","updated_at":"` + now + `"}]}`))
	case "POST /v1/admin/certificates/cert_1/renew":
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"renewal_id":"ren_1","certificate_id":"cert_1","status":"scheduled","scheduled_at":"` + now + `"}`))
	case "POST /v1/admin/certificates/cert_1/revoke":
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"not found","request_id":"req"}}`))
	}
}

func runJSONCLI(t *testing.T, socket string, args ...string) map[string]any {
	t.Helper()
	ui, out, errOut := newTestUI()
	full := append([]string{}, args...)
	full = append(full, "--socket", socket, "--actor", "tester", "--json")
	if err := runUI(ui, full); err != nil {
		t.Fatalf("runUI(%v): %v\nstderr:\n%s", args, err, errOut.String())
	}
	var decoded map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("runUI(%v) stdout is not JSON: %v\n%s", args, err, out.String())
	}
	return decoded
}

func assertBodyValue(t *testing.T, body map[string]any, key string, want any) {
	t.Helper()
	got, ok := body[key]
	if !ok {
		t.Fatalf("request body missing %q: %+v", key, body)
	}
	if got != want {
		t.Fatalf("request body %q = %#v, want %#v (body=%+v)", key, got, want, body)
	}
}

func TestAdminCLIDNSAndDomainCommands(t *testing.T) {
	f := startCLIFixture(t)

	out := runJSONCLI(t, f.socket, "dns", "list")
	req := f.take()
	if req.Method != http.MethodGet || req.URI != "/v1/admin/providers" || req.Actor != "tester" {
		t.Fatalf("dns list request = %+v", req)
	}
	providers := out["providers"].([]any)
	if len(providers) != 1 || providers[0].(map[string]any)["name"] != "cf" {
		t.Fatalf("dns list output = %+v", out)
	}

	out = runJSONCLI(t, f.socket, "dns", "add", "--name", "cf", "--kind", "cloudflare", "--zone", "example.com", "--timeout", "5s", "--api-token", "tok")
	req = f.take()
	if req.Method != http.MethodPost || req.URI != "/v1/admin/providers" {
		t.Fatalf("dns add request = %+v", req)
	}
	assertBodyValue(t, req.Body, "name", "cf")
	assertBodyValue(t, req.Body, "kind", "cloudflare")
	assertBodyValue(t, req.Body, "api_token", "tok")
	if strings.Contains(strings.ToLower(jsonString(t, out)), "tok\"") || strings.Contains(jsonString(t, out), "api_token") {
		t.Fatalf("dns add output leaked credential: %+v", out)
	}

	out = runJSONCLI(t, f.socket, "domain", "list")
	req = f.take()
	if req.Method != http.MethodGet || req.URI != "/v1/admin/domains" {
		t.Fatalf("domain list request = %+v", req)
	}
	if len(out["domains"].([]any)) != 1 {
		t.Fatalf("domain list output = %+v", out)
	}

	out = runJSONCLI(t, f.socket, "domain", "add", "--name", "api.example.com", "--zone", "example.com", "--dns-provider", "cf", "--notes", "edge")
	req = f.take()
	if req.Method != http.MethodPost || req.URI != "/v1/admin/domains" {
		t.Fatalf("domain add request = %+v", req)
	}
	assertBodyValue(t, req.Body, "name", "api.example.com")
	assertBodyValue(t, req.Body, "zone", "example.com")
	assertBodyValue(t, req.Body, "dns_provider", "cf")
	assertBodyValue(t, req.Body, "notes", "edge")
}

func jsonString(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

func TestAdminCLIAgentCommands(t *testing.T) {
	f := startCLIFixture(t)

	out := runJSONCLI(t, f.socket, "agent", "list")
	req := f.take()
	if req.Method != http.MethodGet || req.URI != "/v1/admin/agents" {
		t.Fatalf("agent list request = %+v", req)
	}
	agents := out["agents"].([]any)
	if len(agents) != 1 || agents[0].(map[string]any)["id"] != "agt_1" {
		t.Fatalf("agent list output = %+v", out)
	}

	out = runJSONCLI(t, f.socket, "agent", "create", "--name", "edge", "--grants", "api.example.com,www.example.com", "--grants", "cdn.example.com", "--version", "1.0")
	req = f.take()
	if req.Method != http.MethodPost || req.URI != "/v1/admin/agents" {
		t.Fatalf("agent create request = %+v", req)
	}
	assertBodyValue(t, req.Body, "name", "edge")
	assertBodyValue(t, req.Body, "version", "1.0")
	grants := req.Body["grants"].([]any)
	if len(grants) != 3 || grants[2] != "cdn.example.com" {
		t.Fatalf("agent create grants = %#v", grants)
	}
	if out["enroll_token"] != "enr_secret" {
		t.Fatalf("agent create output = %+v", out)
	}

	out = runJSONCLI(t, f.socket, "agent", "grants", "--id", "agt_1", "--grants", "api.example.com,www.example.com")
	req = f.take()
	if req.Method != http.MethodPost || req.URI != "/v1/admin/agents/agt_1/grants" {
		t.Fatalf("agent grants request = %+v", req)
	}
	if grants := req.Body["grants"].([]any); len(grants) != 2 || grants[1] != "www.example.com" {
		t.Fatalf("agent grants body = %#v", req.Body)
	}
	if len(out["grants"].([]any)) != 2 {
		t.Fatalf("agent grants output = %+v", out)
	}

	runJSONCLI(t, f.socket, "agent", "grants", "--id", "agt_1", "--grants", "")
	req = f.take()
	if grants, ok := req.Body["grants"].([]any); !ok || len(grants) != 0 {
		t.Fatalf("agent clear grants body = %#v", req.Body)
	}

	out = runJSONCLI(t, f.socket, "agent", "revoke", "--id", "agt_1")
	req = f.take()
	if req.Method != http.MethodPost || req.URI != "/v1/admin/agents/agt_1/revoke" || out["revoked"] != true {
		t.Fatalf("agent revoke request=%+v output=%+v", req, out)
	}
}

func TestAdminCLIIssueOrderAndCertCommands(t *testing.T) {
	f := startCLIFixture(t)

	out := runJSONCLI(t, f.socket, "issue", "--domain", "api.example.com", "--domain", "www.example.com", "--challenge", "dns-01", "--dns-provider", "cf", "--account", "acct_1", "--idempotency-key", "idem-1")
	req := f.take()
	if req.Method != http.MethodPost || req.URI != "/v1/admin/orders" {
		t.Fatalf("issue request = %+v", req)
	}
	names := req.Body["names"].([]any)
	if len(names) != 2 || names[0] != "api.example.com" || names[1] != "www.example.com" {
		t.Fatalf("issue names = %#v", names)
	}
	assertBodyValue(t, req.Body, "challenge", "dns-01")
	assertBodyValue(t, req.Body, "dns_provider", "cf")
	assertBodyValue(t, req.Body, "account_id", "acct_1")
	assertBodyValue(t, req.Body, "idempotency_key", "idem-1")
	if out["order_id"] != "ord_1" || out["status"] != "awaiting_dns" {
		t.Fatalf("issue output = %+v", out)
	}

	out = runJSONCLI(t, f.socket, "issue", "--domains", "a.example.com,b.example.com")
	req = f.take()
	if names := req.Body["names"].([]any); len(names) != 2 || names[1] != "b.example.com" {
		t.Fatalf("issue --domains names = %#v", names)
	}

	out = runJSONCLI(t, f.socket, "order", "show", "--id", "ord_1")
	req = f.take()
	if req.Method != http.MethodGet || req.URI != "/v1/admin/orders/ord_1" || out["id"] != "ord_1" || out["attempts"].(float64) != 1 {
		t.Fatalf("order show request=%+v output=%+v", req, out)
	}

	out = runJSONCLI(t, f.socket, "order", "continue", "--id", "ord_1")
	req = f.take()
	if req.Method != http.MethodPost || req.URI != "/v1/admin/orders/ord_1/continue" || req.Body["cancel"] != false || out["action"] != "continued" {
		t.Fatalf("order continue request=%+v output=%+v", req, out)
	}

	out = runJSONCLI(t, f.socket, "order", "continue", "--id", "ord_1", "--cancel")
	req = f.take()
	if req.Body["cancel"] != true || out["action"] != "canceled" {
		t.Fatalf("order cancel request=%+v output=%+v", req, out)
	}

	out = runJSONCLI(t, f.socket, "cert", "list", "--expiring", "30d")
	req = f.take()
	if req.Method != http.MethodGet || req.URI != "/v1/admin/certificates?expiring=30d" {
		t.Fatalf("cert list request = %+v", req)
	}
	certs := out["certificates"].([]any)
	if len(certs) != 1 || certs[0].(map[string]any)["id"] != "cert_1" {
		t.Fatalf("cert list output = %+v", out)
	}

	out = runJSONCLI(t, f.socket, "cert", "renew", "--id", "cert_1")
	req = f.take()
	if req.Method != http.MethodPost || req.URI != "/v1/admin/certificates/cert_1/renew" || out["renewal_id"] != "ren_1" {
		t.Fatalf("cert renew request=%+v output=%+v", req, out)
	}

	out = runJSONCLI(t, f.socket, "cert", "revoke", "--id", "cert_1", "--reason", "1")
	req = f.take()
	if req.Method != http.MethodPost || req.URI != "/v1/admin/certificates/cert_1/revoke" || req.Body["reason"].(float64) != 1 || out["revoked"] != true {
		t.Fatalf("cert revoke request=%+v output=%+v", req, out)
	}
}

func TestAdminCLIValidationAndErrors(t *testing.T) {
	ui, _, _ := newTestUI()
	err := runUI(ui, []string{"issue"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("issue without domains = %v, want usageError", err)
	}
	ui, _, _ = newTestUI()
	err = runUI(ui, []string{"dns", "add", "--name", "cf"})
	if !errors.As(err, &usage) || !strings.Contains(err.Error(), "--kind") {
		t.Fatalf("dns add without kind = %v", err)
	}
	ui, _, _ = newTestUI()
	err = runUI(ui, []string{"agent", "grants", "--id", "agt_1"})
	if !errors.As(err, &usage) || !strings.Contains(err.Error(), "--grants") {
		t.Fatalf("agent grants without --grants = %v", err)
	}
	ui, _, _ = newTestUI()
	if err := runUI(ui, []string{"dns", "bogus"}); !errors.As(err, &usage) {
		t.Fatalf("dns bogus = %v, want usageError", err)
	}

	var apiErr = &adminclient.APIError{StatusCode: http.StatusServiceUnavailable, Code: "internal", Message: "master key is not configured"}
	err = adminCallError(apiErr, "provider")
	if !strings.Contains(hintOf(err), "server.yaml") {
		t.Fatalf("503 hint = %q", hintOf(err))
	}
	apiErr = &adminclient.APIError{StatusCode: http.StatusNotFound, Message: "not found"}
	if !strings.Contains(hintOf(adminCallError(apiErr, "certificate")), "certificate id") {
		t.Fatalf("404 hint = %q", hintOf(adminCallError(apiErr, "certificate")))
	}
	if !strings.Contains(hintOf(adminCallError(errors.New("dial unix: no such file"), "order")), "--socket") {
		t.Fatalf("transport hint = %q", hintOf(adminCallError(errors.New("dial unix"), "order")))
	}
}

func TestKeysCommandsListAndRotate(t *testing.T) {
	dataDir := t.TempDir()
	ui, out, _ := newTestUI()
	if err := runUI(ui, []string{"keys", "list", "--data-dir", dataDir, "--json"}); err != nil {
		t.Fatalf("keys list empty: %v", err)
	}
	var report keysListReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode keys list: %v\n%s", err, out.String())
	}
	if report.Count != 0 || len(report.Keys) != 0 || report.ActiveKID != "" {
		t.Fatalf("empty keys report = %+v", report)
	}

	ui, out, _ = newTestUI()
	if err := runUI(ui, []string{"keys", "rotate-token", "--data-dir", dataDir, "--json"}); err != nil {
		t.Fatalf("keys rotate-token: %v", err)
	}
	if strings.Contains(out.String(), "PRIVATE KEY") {
		t.Fatalf("rotate output leaked private key material: %s", out.String())
	}
	var rotated keyRotateReport
	if err := json.Unmarshal(out.Bytes(), &rotated); err != nil {
		t.Fatalf("decode rotate report: %v\n%s", err, out.String())
	}
	if rotated.KID == "" || !rotated.RestartNeeded || rotated.Path != filepath.Join(dataDir, "token-signing", rotated.KID+".key") {
		t.Fatalf("rotate report = %+v", rotated)
	}
	if info, err := os.Stat(rotated.Path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("rotated key file: info=%v err=%v", info, err)
	}

	ui, out, _ = newTestUI()
	if err := runUI(ui, []string{"keys", "list", "--data-dir", dataDir, "--json"}); err != nil {
		t.Fatalf("keys list after rotate: %v", err)
	}
	report = keysListReport{}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode keys list: %v", err)
	}
	if report.Count != 1 || report.ActiveKID != rotated.KID || !report.Keys[0].Active {
		t.Fatalf("keys report after rotate = %+v", report)
	}
	humanUI, humanOut, _ := newTestUI()
	if err := runUI(humanUI, []string{"keys", "list", "--data-dir", dataDir}); err != nil {
		t.Fatalf("keys list human: %v", err)
	}
	if !strings.Contains(humanOut.String(), rotated.KID) || !strings.Contains(humanOut.String(), "*") {
		t.Fatalf("human keys list = %q", humanOut.String())
	}
}

func TestAdminCLIHumanOutput(t *testing.T) {
	f := startCLIFixture(t)
	cases := [][]string{
		{"dns", "list"},
		{"domain", "list"},
		{"agent", "list"},
		{"order", "show", "--id", "ord_1"},
		{"cert", "list"},
	}
	for _, args := range cases {
		ui, out, errOut := newTestUI()
		full := append(append([]string{}, args...), "--socket", f.socket)
		if err := runUI(ui, full); err != nil {
			t.Fatalf("runUI(%v): %v", args, err)
		}
		if strings.TrimSpace(out.String()) == "" {
			t.Errorf("%v produced no stdout", args)
		}
		if strings.Contains(out.String(), "PRIVATE KEY") {
			t.Errorf("%v leaked private key material", args)
		}
		_ = errOut
	}
}
