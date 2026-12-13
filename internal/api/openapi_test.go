package api

import (
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// openAPIDoc is the subset of the OpenAPI document the route contract test
// needs. Keeping it small avoids adding an OpenAPI dependency just to verify
// path/method coverage.
type openAPIDoc struct {
	OpenAPI    string                                 `yaml:"openapi"`
	Info       openAPIInfo                            `yaml:"info"`
	Paths      map[string]map[string]openAPIOperation `yaml:"paths"`
	Components openAPIComponents                      `yaml:"components"`
}

type openAPIInfo struct {
	Title   string `yaml:"title"`
	Version string `yaml:"version"`
}

type openAPIComponents struct {
	Parameters      map[string]openAPIParameter      `yaml:"parameters"`
	SecuritySchemes map[string]openAPISecurityScheme `yaml:"securitySchemes"`
}

type openAPISecurityScheme struct {
	Type string `yaml:"type"`
	In   string `yaml:"in"`
	Name string `yaml:"name"`
}

type openAPISchema struct {
	Type   string `yaml:"type"`
	Format string `yaml:"format"`
}

type openAPIOperation struct {
	OperationID string                     `yaml:"operationId"`
	Summary     string                     `yaml:"summary"`
	Security    []map[string][]string      `yaml:"security"`
	Parameters  []openAPIParameter         `yaml:"parameters"`
	Responses   map[string]openAPIResponse `yaml:"responses"`
}

// openAPIResponse captures the parts of a response object the contract tests
// inspect. A response is either inline (description/content) or a $ref into
// components.responses.
type openAPIResponse struct {
	Description string                      `yaml:"description"`
	Ref         string                      `yaml:"$ref"`
	Content     map[string]openAPIMediaType `yaml:"content"`
}

type openAPIMediaType struct {
	Schema any `yaml:"schema"`
}

// openAPIParameter handles both inline parameters and `$ref` entries pointing
// at components.parameters. Shared path parameters are refs in the spec, so the
// contract test has to resolve them to see name/in.
type openAPIParameter struct {
	Name        string        `yaml:"name"`
	In          string        `yaml:"in"`
	Ref         string        `yaml:"$ref"`
	Description string        `yaml:"description"`
	Schema      openAPISchema `yaml:"schema"`
}

// resolve returns the inline name/in, following a components.parameters ref
// when present. An unresolvable ref is reported through ok=false.
func (p openAPIParameter) resolve(doc *openAPIDoc) (openAPIParameter, bool) {
	if p.Ref == "" {
		return p, true
	}
	const prefix = "#/components/parameters/"
	if !strings.HasPrefix(p.Ref, prefix) {
		return p, false
	}
	resolved, ok := doc.Components.Parameters[strings.TrimPrefix(p.Ref, prefix)]
	if !ok {
		return p, false
	}
	return resolved, true
}

var httpMethods = map[string]bool{
	http.MethodGet:     true,
	http.MethodPost:    true,
	http.MethodPut:     true,
	http.MethodPatch:   true,
	http.MethodDelete:  true,
	http.MethodHead:    true,
	http.MethodOptions: true,
}

// TestOpenAPIRouteContract keeps docs/openapi.yaml in lockstep with the route
// tables. Adding a handler without documenting it (or documenting a removed
// endpoint) fails here instead of silently drifting from the published API.
func TestOpenAPIRouteContract(t *testing.T) {
	raw, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("read docs/openapi.yaml: %v", err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse docs/openapi.yaml: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1") {
		t.Fatalf("openapi version = %q, want 3.1.x", doc.OpenAPI)
	}
	header, ok := doc.Components.SecuritySchemes["agentHeader"]
	if !ok {
		t.Fatal("docs/openapi.yaml does not define the agentHeader security scheme")
	}
	if header.Type != "apiKey" || header.In != "header" || header.Name != "X-CW-Agent" {
		t.Fatalf("agentHeader scheme = %+v, want apiKey in header named X-CW-Agent", header)
	}

	admin := NewAdminAPI(nil)
	agent := NewAgentAPI(nil, nil, nil, nil)
	routes := append(admin.adminRouteTable(), agent.agentRouteTable()...)

	type routeInfo struct {
		auth bool
	}
	routeSet := make(map[string]routeInfo, len(routes))
	for _, rt := range routes {
		key := routeKey(rt.method, rt.pattern)
		if _, dup := routeSet[key]; dup {
			t.Fatalf("duplicate route registration: %s", key)
		}
		routeSet[key] = routeInfo{auth: rt.agentAuth}
	}

	specSet := make(map[string]openAPIOperation)
	operationIDs := make(map[string]string)
	for path, methods := range doc.Paths {
		for method, op := range methods {
			if !httpMethods[strings.ToUpper(method)] {
				continue // path-level parameters or extensions
			}
			key := routeKey(method, path)
			if _, dup := specSet[key]; dup {
				t.Fatalf("duplicate OpenAPI operation: %s", key)
			}
			specSet[key] = op

			if op.OperationID == "" {
				t.Errorf("%s: missing operationId", key)
			} else if prev, dup := operationIDs[op.OperationID]; dup {
				t.Errorf("%s: duplicate operationId %q (also %s)", key, op.OperationID, prev)
			} else {
				operationIDs[op.OperationID] = key
			}
			if strings.TrimSpace(op.Summary) == "" {
				t.Errorf("%s: missing summary", key)
			}
			if len(op.Responses) == 0 {
				t.Errorf("%s: missing responses", key)
			}
			if !hasSuccessOrReservedResponse(op.Responses) {
				t.Errorf("%s: responses %v lack a 2xx or documented 501", key, responseCodes(op.Responses))
			}
			assertPathParameters(t, &doc, key, path, op.Parameters)
		}
	}

	for key, info := range routeSet {
		op, ok := specSet[key]
		if !ok {
			t.Errorf("route %s is not documented in docs/openapi.yaml", key)
			continue
		}
		if info.auth && !hasSecurityScheme(op.Security, "agentBearer") {
			t.Errorf("route %s requires bearer auth but OpenAPI operation does not declare agentBearer", key)
		}
		if info.auth && !hasSecurityScheme(op.Security, "agentHeader") {
			t.Errorf("route %s requires X-CW-Agent but OpenAPI operation does not declare agentHeader", key)
		}
		if !info.auth && hasSecurityScheme(op.Security, "agentBearer") {
			t.Errorf("route %s is public but OpenAPI operation requires agentBearer", key)
		}
		if !info.auth && hasSecurityScheme(op.Security, "agentHeader") {
			t.Errorf("route %s is public but OpenAPI operation requires agentHeader", key)
		}
	}
	for key := range specSet {
		if _, ok := routeSet[key]; !ok {
			t.Errorf("OpenAPI documents %s but no handler is registered", key)
		}
	}
}

func routeKey(method, pattern string) string {
	return strings.ToUpper(method) + " " + pattern
}

func hasSuccessOrReservedResponse(responses map[string]openAPIResponse) bool {
	for code := range responses {
		switch {
		case strings.HasPrefix(code, "2"):
			return true
		case code == "501":
			return true
		}
	}
	return false
}

func responseCodes(responses map[string]openAPIResponse) []string {
	codes := make([]string, 0, len(responses))
	for code := range responses {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}

func hasSecurityScheme(security []map[string][]string, want string) bool {
	for _, requirement := range security {
		if _, ok := requirement[want]; ok {
			return true
		}
	}
	return false
}

func assertPathParameters(t *testing.T, doc *openAPIDoc, key, path string, params []openAPIParameter) {
	t.Helper()
	declared := make(map[string]bool, len(params))
	for _, p := range params {
		resolved, ok := p.resolve(doc)
		if !ok {
			t.Errorf("%s: unresolvable parameter ref %q", key, p.Ref)
			continue
		}
		if resolved.In == "path" {
			declared[resolved.Name] = true
		}
	}
	for _, segment := range strings.Split(path, "/") {
		if !strings.HasPrefix(segment, "{") || !strings.HasSuffix(segment, "}") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(segment, "{"), "}")
		if !declared[name] {
			t.Errorf("%s: path parameter %q is not declared with in: path", key, name)
		}
		delete(declared, name)
	}
	for name := range declared {
		t.Errorf("%s: declares unused path parameter %q", key, name)
	}
}

// TestOpenAPIOperationIDsAreUnique is implied by the route contract, but a
// standalone assertion makes the failure message obvious when the spec is
// generated or edited by hand.
func TestOpenAPIOperationIDsAreUnique(t *testing.T) {
	raw, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("read docs/openapi.yaml: %v", err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse docs/openapi.yaml: %v", err)
	}
	seen := map[string]string{}
	for path, methods := range doc.Paths {
		for method, op := range methods {
			if !httpMethods[strings.ToUpper(method)] || op.OperationID == "" {
				continue
			}
			key := fmt.Sprintf("%s %s", strings.ToUpper(method), path)
			if prev, ok := seen[op.OperationID]; ok {
				t.Fatalf("operationId %q used by both %s and %s", op.OperationID, prev, key)
			}
			seen[op.OperationID] = key
		}
	}
}

// TestOpenAPIResponseContract pins the status codes each handler can actually
// emit. Route coverage alone would still let the published contract promise a
// 409 the handler never returns, or omit the 410/429 path clients must handle,
// so every endpoint gets an explicit response-set assertion here.
func TestOpenAPIResponseContract(t *testing.T) {
	// The order and renewal handlers map every service error to 400/409 and
	// never call writeServiceError, so a documented 500 would be unreachable.
	expected := map[string][]string{
		"GET /v1/admin/status":                               {"200", "500"},
		"GET /v1/admin/agents":                               {"200", "500"},
		"GET /v1/admin/audit":                                {"200", "400", "500", "503"},
		"POST /v1/admin/providers":                           {"501"},
		"POST /v1/admin/domains":                             {"501"},
		"POST /v1/admin/agents":                              {"201", "400", "409", "500", "503"},
		"POST /v1/admin/agents/{id}/grants":                  {"200", "400", "404", "500"},
		"POST /v1/admin/agents/{id}/revoke":                  {"204", "404", "500"},
		"POST /v1/admin/orders":                              {"202", "400", "409", "503"},
		"POST /v1/admin/orders/{id}/continue":                {"204", "400", "409", "503"},
		"POST /v1/admin/certificates/{id}/renew":             {"202", "404", "409", "503"},
		"POST /v1/admin/certificates/{id}/revoke":            {"204", "400", "404", "500", "502", "503"},
		"POST /v1/admin/dashboard/publish":                   {"501"},
		"POST /v1/admin/backup":                              {"501"},
		"POST /v1/admin/verify":                              {"501"},
		"POST /v1/agent/enroll":                              {"201", "400", "401", "500", "503"},
		"POST /v1/agent/token/refresh":                       {"200", "400", "401", "500", "503"},
		"GET /v1/agent/certificates":                         {"200", "401", "403", "500", "503"},
		"GET /v1/agent/certificates/{certID}":                {"200", "401", "403", "404", "500", "503"},
		"GET /v1/agent/certificates/{certID}/bundle":         {"200", "304", "401", "403", "404", "410", "500", "503"},
		"POST /v1/agent/reports":                             {"204", "400", "401", "403", "404", "410", "500", "503"},
		"POST /v1/agent/certificates/{certID}/renew-request": {"202", "400", "401", "403", "404", "410", "429", "500", "503"},
		"GET /healthz":                                       {"200"},
		"GET /readyz":                                        {"200", "503"},
		"GET /metrics":                                       {"200"},
	}

	raw, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("read docs/openapi.yaml: %v", err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse docs/openapi.yaml: %v", err)
	}

	seen := make(map[string]bool, len(expected))
	for path, methods := range doc.Paths {
		for method, op := range methods {
			if !httpMethods[strings.ToUpper(method)] {
				continue
			}
			key := routeKey(method, path)
			want, ok := expected[key]
			if !ok {
				t.Errorf("%s: no response contract entry; add one to TestOpenAPIResponseContract", key)
				continue
			}
			seen[key] = true

			want = append([]string(nil), want...)
			sort.Strings(want)
			got := responseCodes(op.Responses)
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("%s: documented responses %v, want %v", key, got, want)
			}

			for _, code := range want {
				if !strings.HasPrefix(code, "2") || code == "204" || code == "304" {
					continue
				}
				resp := op.Responses[code]
				if resp.Ref != "" {
					continue
				}
				if len(resp.Content) == 0 {
					t.Errorf("%s %s: success response has no content schema", key, code)
					continue
				}
				for mediaType, media := range resp.Content {
					if media.Schema == nil {
						t.Errorf("%s %s: %s has no schema", key, code, mediaType)
					}
				}
			}
		}
	}
	for key := range expected {
		if !seen[key] {
			t.Errorf("%s: response contract entry has no matching OpenAPI operation", key)
		}
	}
}

// TestOpenAPIAuditTimeParametersAllowDateOnly keeps the audit query contract in
// sync with the handler, which accepts both RFC3339 timestamps and YYYY-MM-DD
// dates. Declaring format: date-time here would reject the documented date-only
// form in strict OpenAPI clients.
func TestOpenAPIAuditTimeParametersAllowDateOnly(t *testing.T) {
	raw, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("read docs/openapi.yaml: %v", err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse docs/openapi.yaml: %v", err)
	}
	op, ok := doc.Paths["/v1/admin/audit"]["get"]
	if !ok {
		t.Fatal("docs/openapi.yaml is missing GET /v1/admin/audit")
	}
	found := map[string]bool{}
	for _, param := range op.Parameters {
		if param.Name != "since" && param.Name != "until" {
			continue
		}
		found[param.Name] = true
		if param.Schema.Format == "date-time" {
			t.Errorf("%s declares format: date-time but the handler accepts YYYY-MM-DD", param.Name)
		}
		if !strings.Contains(param.Description, "YYYY-MM-DD") {
			t.Errorf("%s description does not document the date-only form", param.Name)
		}
	}
	for _, name := range []string{"since", "until"} {
		if !found[name] {
			t.Errorf("GET /v1/admin/audit is missing the %s parameter", name)
		}
	}
}

// TestOpenAPIVersionMatchesProductVersion keeps the published contract tied to
// the release version. The release bundle verifier enforces the same equality,
// so a VERSION bump without updating docs/openapi.yaml fails both go test and
// make release-verify.
func TestOpenAPIVersionMatchesProductVersion(t *testing.T) {
	raw, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("read docs/openapi.yaml: %v", err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse docs/openapi.yaml: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1") {
		t.Fatalf("openapi version = %q, want 3.1.x", doc.OpenAPI)
	}
	versionRaw, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	want := strings.TrimSpace(string(versionRaw))
	if doc.Info.Version != want {
		t.Fatalf("docs/openapi.yaml info.version = %q, want VERSION %q", doc.Info.Version, want)
	}
	if strings.TrimSpace(doc.Info.Title) == "" {
		t.Fatal("docs/openapi.yaml info.title is empty")
	}
}
