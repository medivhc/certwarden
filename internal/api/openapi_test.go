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
	Responses       map[string]openAPIResponse       `yaml:"responses"`
	Schemas         map[string]openAPISchema         `yaml:"schemas"`
}

type openAPISecurityScheme struct {
	Type   string `yaml:"type"`
	Scheme string `yaml:"scheme"`
	In     string `yaml:"in"`
	Name   string `yaml:"name"`
}

type openAPISchema struct {
	Ref                  string                   `yaml:"$ref"`
	Type                 string                   `yaml:"type"`
	Format               string                   `yaml:"format"`
	Properties           map[string]openAPISchema `yaml:"properties"`
	Required             []string                 `yaml:"required"`
	Items                *openAPISchema           `yaml:"items"`
	Enum                 []string                 `yaml:"enum"`
	Minimum              *float64                 `yaml:"minimum"`
	Maximum              *float64                 `yaml:"maximum"`
	Default              any                      `yaml:"default"`
	AdditionalProperties *bool                    `yaml:"additionalProperties"`
}

// resolve follows a components.schemas ref. Inline schemas are returned as-is.
func (s openAPISchema) resolve(doc *openAPIDoc) (openAPISchema, bool) {
	if s.Ref == "" {
		return s, true
	}
	const prefix = "#/components/schemas/"
	if !strings.HasPrefix(s.Ref, prefix) {
		return s, false
	}
	resolved, ok := doc.Components.Schemas[strings.TrimPrefix(s.Ref, prefix)]
	return resolved, ok
}

type openAPIOperation struct {
	OperationID  string                     `yaml:"operationId"`
	Summary      string                     `yaml:"summary"`
	Security     []map[string][]string      `yaml:"security"`
	Parameters   []openAPIParameter         `yaml:"parameters"`
	RequestBody  *openAPIRequestBody        `yaml:"requestBody"`
	MaxBodyBytes *int64                     `yaml:"x-max-body-bytes"`
	Responses    map[string]openAPIResponse `yaml:"responses"`
}

type openAPIRequestBody struct {
	Required bool                        `yaml:"required"`
	Content  map[string]openAPIMediaType `yaml:"content"`
}

type openAPIHeader struct {
	Description string        `yaml:"description"`
	Schema      openAPISchema `yaml:"schema"`
}

// openAPIResponse captures the parts of a response object the contract tests
// inspect. A response is either inline (description/content) or a $ref into
// components.responses.
type openAPIResponse struct {
	Description string                      `yaml:"description"`
	Ref         string                      `yaml:"$ref"`
	Headers     map[string]openAPIHeader    `yaml:"headers"`
	Content     map[string]openAPIMediaType `yaml:"content"`
}

// resolve follows a components.responses ref. Inline responses are returned
// as-is.
func (r openAPIResponse) resolve(doc *openAPIDoc) (openAPIResponse, bool) {
	if r.Ref == "" {
		return r, true
	}
	const prefix = "#/components/responses/"
	if !strings.HasPrefix(r.Ref, prefix) {
		return r, false
	}
	resolved, ok := doc.Components.Responses[strings.TrimPrefix(r.Ref, prefix)]
	return resolved, ok
}

type openAPIMediaType struct {
	Schema *openAPISchema `yaml:"schema"`
}

// openAPIParameter handles both inline parameters and `$ref` entries pointing
// at components.parameters. Shared path parameters are refs in the spec, so the
// contract test has to resolve them to see name/in.
type openAPIParameter struct {
	Name        string        `yaml:"name"`
	In          string        `yaml:"in"`
	Ref         string        `yaml:"$ref"`
	Description string        `yaml:"description"`
	Required    bool          `yaml:"required"`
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
	bearer, ok := doc.Components.SecuritySchemes["agentBearer"]
	if !ok {
		t.Fatal("docs/openapi.yaml does not define the agentBearer security scheme")
	}
	if bearer.Type != "http" || bearer.Scheme != "bearer" {
		t.Fatalf("agentBearer scheme = %+v, want http bearer", bearer)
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
		if info.auth && !hasCombinedSecurityScheme(op.Security, "agentBearer", "agentHeader") {
			t.Errorf("route %s requires bearer auth + X-CW-Agent but OpenAPI does not declare both in one requirement", key)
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

// hasCombinedSecurityScheme requires every named scheme in the same security
// requirement. Separate requirement objects are OR-ed by OpenAPI, which would
// let a client send only one of the two agent credentials.
func hasCombinedSecurityScheme(security []map[string][]string, names ...string) bool {
	for _, requirement := range security {
		matched := true
		for _, name := range names {
			if _, ok := requirement[name]; !ok {
				matched = false
				break
			}
		}
		if matched {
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

// requestContract pins the published request body for one operation.
type requestContract struct {
	schema   string // component schema name
	required bool
}

// successContract pins the published success response for one operation. An
// empty mediaType means the success status carries no body (204/304).
type successContract struct {
	code      string
	mediaType string
	schema    string // component schema name; empty means inline text
}

// operationContract is the per-endpoint contract table. Every operation in
// docs/openapi.yaml must have an entry and every entry must name a real
// operation, so adding a handler or a spec path cannot bypass the audit.
type operationContract struct {
	responses []string
	request   *requestContract
	success   successContract
	// headers is keyed by response code so conditional paths (304) can carry
	// their own headers without loosening the assertion for every response.
	headers map[string][]string
	// rawErrors lists non-2xx response codes that intentionally do not use
	// ErrorEnvelope. Only /readyz 503 has one: it returns the same Readiness
	// document as the 200 path so probes can inspect per-check state.
	rawErrors map[string]bool
}

var openAPIContracts = map[string]operationContract{
	"GET /v1/admin/status": {
		responses: []string{"200", "500"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "AdminStatus"},
	},
	"GET /v1/admin/agents": {
		responses: []string{"200", "500"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "AgentList"},
	},
	"POST /v1/admin/agents": {
		responses: []string{"201", "400", "409", "500", "503"},
		request:   &requestContract{schema: "CreateAgentRequest", required: true},
		success:   successContract{code: "201", mediaType: "application/json", schema: "CreateAgentResponse"},
	},
	"GET /v1/admin/audit": {
		responses: []string{"200", "400", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "AuditList"},
	},
	"GET /v1/admin/providers": {
		responses: []string{"200", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "DNSProviderList"},
	},
	"POST /v1/admin/providers": {
		responses: []string{"200", "400", "500", "503"},
		request:   &requestContract{schema: "CreateDNSProviderRequest", required: true},
		success:   successContract{code: "200", mediaType: "application/json", schema: "DNSProviderResponse"},
	},
	"GET /v1/admin/domains": {
		responses: []string{"200", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "DomainList"},
	},
	"POST /v1/admin/domains": {
		responses: []string{"200", "400", "500", "503"},
		request:   &requestContract{schema: "CreateDomainRequest", required: true},
		success:   successContract{code: "200", mediaType: "application/json", schema: "DomainResponse"},
	},
	"POST /v1/admin/agents/{id}/grants": {
		responses: []string{"200", "400", "404", "500"},
		request:   &requestContract{schema: "GrantsRequest", required: true},
		success:   successContract{code: "200", mediaType: "application/json", schema: "GrantsResponse"},
	},
	"POST /v1/admin/agents/{id}/revoke": {
		responses: []string{"204", "404", "500"},
		success:   successContract{code: "204"},
	},
	"POST /v1/admin/orders": {
		responses: []string{"202", "400", "409", "503"},
		request:   &requestContract{schema: "CreateOrderRequest", required: true},
		success:   successContract{code: "202", mediaType: "application/json", schema: "OrderAccepted"},
	},
	"GET /v1/admin/orders/{id}": {
		responses: []string{"200", "404", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "AdminOrder"},
	},
	"POST /v1/admin/orders/{id}/continue": {
		responses: []string{"204", "400", "409", "503"},
		request:   &requestContract{schema: "ContinueOrderRequest", required: false},
		success:   successContract{code: "204"},
	},
	"GET /v1/admin/certificates": {
		responses: []string{"200", "400", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "AdminCertificateList"},
	},
	"POST /v1/admin/certificates/{id}/renew": {
		responses: []string{"202", "404", "409", "503"},
		success:   successContract{code: "202", mediaType: "application/json", schema: "RenewAccepted"},
	},
	"POST /v1/admin/certificates/{id}/revoke": {
		responses: []string{"204", "400", "404", "500", "502", "503"},
		request:   &requestContract{schema: "RevokeCertificateRequest", required: false},
		success:   successContract{code: "204"},
	},
	"POST /v1/admin/dashboard/publish": {
		responses: []string{"200", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "Snapshot"},
	},
	"POST /v1/admin/backup": {
		responses: []string{"200", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "BackupResponse"},
	},
	"POST /v1/admin/verify": {
		responses: []string{"200", "400", "503"},
		request:   &requestContract{schema: "VerifyRequest", required: false},
		success:   successContract{code: "200", mediaType: "application/json", schema: "VerifyReport"},
	},

	"POST /v1/agent/enroll": {
		responses: []string{"201", "400", "401", "500", "503"},
		request:   &requestContract{schema: "EnrollRequest", required: true},
		success:   successContract{code: "201", mediaType: "application/json", schema: "EnrollResponse"},
	},
	"POST /v1/agent/token/refresh": {
		responses: []string{"200", "400", "401", "500", "503"},
		request:   &requestContract{schema: "RefreshRequest", required: true},
		success:   successContract{code: "200", mediaType: "application/json", schema: "RefreshResponse"},
	},
	"GET /v1/agent/certificates": {
		responses: []string{"200", "400", "401", "403", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "CertificateList"},
	},
	"GET /v1/agent/certificates/{certID}": {
		responses: []string{"200", "400", "401", "403", "404", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "CertificateMeta"},
	},
	"GET /v1/agent/certificates/{certID}/bundle": {
		responses: []string{"200", "304", "400", "401", "403", "404", "410", "500", "503"},
		success:   successContract{code: "200", mediaType: "application/vnd.certwarden.bundle+json", schema: "Bundle"},
		headers: map[string][]string{
			"200": {"ETag", "X-CW-Fingerprint"},
			"304": {"ETag"},
		},
	},
	"POST /v1/agent/reports": {
		responses: []string{"204", "400", "401", "403", "404", "410", "500", "503"},
		request:   &requestContract{schema: "AgentReport", required: true},
		success:   successContract{code: "204"},
	},
	"POST /v1/agent/certificates/{certID}/renew-request": {
		responses: []string{"202", "400", "401", "403", "404", "410", "429", "500", "503"},
		request:   &requestContract{schema: "RenewRequest", required: false},
		success:   successContract{code: "202", mediaType: "application/json", schema: "RenewalResponse"},
	},

	"GET /healthz": {
		responses: []string{"200"},
		success:   successContract{code: "200", mediaType: "text/plain"},
	},
	"GET /readyz": {
		responses: []string{"200", "503"},
		success:   successContract{code: "200", mediaType: "application/json", schema: "Readiness"},
		rawErrors: map[string]bool{"503": true},
	},
	"GET /metrics": {
		responses: []string{"200"},
		success:   successContract{code: "200", mediaType: "text/plain"},
	},
}

// TestOpenAPIResponseContract pins the status codes, request bodies, success
// schemas, media types, and response headers each handler can actually emit.
// Route coverage alone would still let the published contract promise a 409 the
// handler never returns, or omit the 410/429 path clients must handle.
func TestOpenAPIResponseContract(t *testing.T) {
	doc := loadOpenAPIDoc(t)

	seen := make(map[string]bool, len(openAPIContracts))
	for path, methods := range doc.Paths {
		for method, op := range methods {
			if !httpMethods[strings.ToUpper(method)] {
				continue
			}
			key := routeKey(method, path)
			contract, ok := openAPIContracts[key]
			if !ok {
				t.Errorf("%s: no contract entry; add one to openAPIContracts", key)
				continue
			}
			seen[key] = true
			assertOperationContract(t, &doc, key, op, contract)
		}
	}
	for key := range openAPIContracts {
		if !seen[key] {
			t.Errorf("%s: contract entry has no matching OpenAPI operation", key)
		}
	}
}

func assertOperationContract(t *testing.T, doc *openAPIDoc, key string, op openAPIOperation, contract operationContract) {
	t.Helper()

	want := append([]string(nil), contract.responses...)
	sort.Strings(want)
	if got := responseCodes(op.Responses); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s: documented responses %v, want %v", key, got, want)
	}

	assertRequestContract(t, doc, key, op, contract.request)
	assertSuccessContract(t, doc, key, op, contract.success)

	for code, resp := range op.Responses {
		resolved, ok := resp.resolve(doc)
		if !ok {
			t.Errorf("%s %s: unresolvable response ref %q", key, code, resp.Ref)
			continue
		}
		assertResponseHeaders(t, key, code, resolved, contract.headers[code])
		if strings.HasPrefix(code, "2") || strings.HasPrefix(code, "3") {
			continue
		}
		if contract.rawErrors[code] {
			continue
		}
		assertJSONSchemaRef(t, doc, key+" "+code, resolved, "ErrorEnvelope")
	}
}

func assertRequestContract(t *testing.T, doc *openAPIDoc, key string, op openAPIOperation, contract *requestContract) {
	t.Helper()
	if contract == nil {
		if op.RequestBody != nil {
			t.Errorf("%s: documents a request body but the handler reads no schema", key)
		}
		return
	}
	if op.RequestBody == nil {
		t.Errorf("%s: missing request body for %s", key, contract.schema)
		return
	}
	if op.RequestBody.Required != contract.required {
		t.Errorf("%s: requestBody.required = %v, want %v", key, op.RequestBody.Required, contract.required)
	}
	if len(op.RequestBody.Content) != 1 {
		t.Errorf("%s: request media types = %v, want exactly application/json", key, mediaTypes(op.RequestBody.Content))
		return
	}
	media, ok := op.RequestBody.Content["application/json"]
	if !ok {
		t.Errorf("%s: request media types = %v, want application/json", key, mediaTypes(op.RequestBody.Content))
		return
	}
	if media.Schema == nil {
		t.Errorf("%s: request body has no schema", key)
		return
	}
	if got, want := media.Schema.Ref, "#/components/schemas/"+contract.schema; got != want {
		t.Errorf("%s: request schema = %q, want %q", key, got, want)
	}
	if _, ok := doc.Components.Schemas[contract.schema]; !ok {
		t.Errorf("%s: request schema %q is not defined", key, contract.schema)
	}
}

func assertSuccessContract(t *testing.T, doc *openAPIDoc, key string, op openAPIOperation, contract successContract) {
	t.Helper()
	if contract.code == "" {
		for code := range op.Responses {
			if strings.HasPrefix(code, "2") {
				t.Errorf("%s: success %s is documented but the contract entry expects no 2xx body", key, code)
			}
		}
		return
	}
	resp, ok := op.Responses[contract.code]
	if !ok {
		t.Errorf("%s: missing documented success response %s", key, contract.code)
		return
	}
	resolved, ok := resp.resolve(doc)
	if !ok {
		t.Errorf("%s %s: unresolvable response ref %q", key, contract.code, resp.Ref)
		return
	}

	if contract.mediaType == "" {
		if len(resolved.Content) != 0 {
			t.Errorf("%s %s: expected no response body, got %v", key, contract.code, mediaTypes(resolved.Content))
		}
		return
	}
	if len(resolved.Content) != 1 {
		t.Errorf("%s %s: response media types = %v, want exactly %s", key, contract.code, mediaTypes(resolved.Content), contract.mediaType)
		return
	}
	media, ok := resolved.Content[contract.mediaType]
	if !ok {
		t.Errorf("%s %s: response media types = %v, want %s", key, contract.code, mediaTypes(resolved.Content), contract.mediaType)
		return
	}
	if media.Schema == nil {
		t.Errorf("%s %s: %s has no schema", key, contract.code, contract.mediaType)
		return
	}
	if contract.schema != "" {
		if got, want := media.Schema.Ref, "#/components/schemas/"+contract.schema; got != want {
			t.Errorf("%s %s: response schema = %q, want %q", key, contract.code, got, want)
		}
		if _, ok := doc.Components.Schemas[contract.schema]; !ok {
			t.Errorf("%s: response schema %q is not defined", key, contract.schema)
		}
	} else if media.Schema.Type != "string" {
		t.Errorf("%s %s: inline %s schema type = %q, want string", key, contract.code, contract.mediaType, media.Schema.Type)
	}
}

func assertResponseHeaders(t *testing.T, key, code string, resp openAPIResponse, want []string) {
	t.Helper()
	got := make([]string, 0, len(resp.Headers))
	for name := range resp.Headers {
		got = append(got, name)
	}
	sort.Strings(got)
	want = append([]string(nil), want...)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s %s: response headers %v, want %v", key, code, got, want)
	}
}

func assertJSONSchemaRef(t *testing.T, doc *openAPIDoc, where string, resp openAPIResponse, schemaName string) {
	t.Helper()
	if len(resp.Content) != 1 {
		t.Errorf("%s: error media types = %v, want exactly application/json", where, mediaTypes(resp.Content))
		return
	}
	media, ok := resp.Content["application/json"]
	if !ok || media.Schema == nil {
		t.Errorf("%s: error response has no application/json schema", where)
		return
	}
	if got, want := media.Schema.Ref, "#/components/schemas/"+schemaName; got != want {
		t.Errorf("%s: error schema = %q, want %q", where, got, want)
	}
	if _, ok := doc.Components.Schemas[schemaName]; !ok {
		t.Errorf("%s: schema %q is not defined", where, schemaName)
	}
}

func mediaTypes(content map[string]openAPIMediaType) []string {
	out := make([]string, 0, len(content))
	for name := range content {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func loadOpenAPIDoc(t *testing.T) openAPIDoc {
	t.Helper()
	raw, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("read docs/openapi.yaml: %v", err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse docs/openapi.yaml: %v", err)
	}
	return doc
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

// parameterExpectation pins the query/header parameters the handlers read.
type parameterExpectation struct {
	in       string
	typ      string
	required bool
	minimum  *float64
	maximum  *float64
	def      any
}

var openAPIParameterExpectations = map[string]map[string]parameterExpectation{
	"GET /v1/admin/audit": {
		"since":  {in: "query", typ: "string"},
		"until":  {in: "query", typ: "string"},
		"actor":  {in: "query", typ: "string"},
		"action": {in: "query", typ: "string"},
		"target": {in: "query", typ: "string"},
		"limit":  {in: "query", typ: "integer", minimum: float64Ptr(1), maximum: float64Ptr(1000), def: 100},
	},
	"GET /v1/admin/certificates": {
		"expiring": {in: "query", typ: "string"},
	},
	"GET /v1/agent/certificates": {
		"domain": {in: "query", typ: "string"},
	},
	"GET /v1/agent/certificates/{certID}/bundle": {
		"certID":        {in: "path", typ: "string", required: true},
		"If-None-Match": {in: "header", typ: "string"},
	},
}

// TestOpenAPIParameterContract keeps query and header parameters aligned with
// the handlers. Path parameters are already checked by the route contract; this
// covers the filters and conditional-request headers clients actually send.
func TestOpenAPIParameterContract(t *testing.T) {
	doc := loadOpenAPIDoc(t)
	seen := make(map[string]bool, len(openAPIParameterExpectations))
	for path, methods := range doc.Paths {
		for method, op := range methods {
			if !httpMethods[strings.ToUpper(method)] {
				continue
			}
			key := routeKey(method, path)
			want := openAPIParameterExpectations[key]
			if len(want) > 0 {
				seen[key] = true
			}
			got := make(map[string]openAPIParameter)
			for _, param := range op.Parameters {
				resolved, ok := param.resolve(&doc)
				if !ok {
					t.Errorf("%s: unresolvable parameter ref %q", key, param.Ref)
					continue
				}
				if resolved.In == "path" {
					if _, expected := want[resolved.Name]; !expected {
						continue // covered by assertPathParameters
					}
				}
				got[resolved.Name] = resolved
			}
			for name, param := range got {
				expected, ok := want[name]
				if !ok {
					t.Errorf("%s: undocumented parameter expectation for %q", key, name)
					continue
				}
				assertParameter(t, key, name, param, expected)
			}
			for name := range want {
				if _, ok := got[name]; !ok {
					t.Errorf("%s: missing documented parameter %q", key, name)
				}
			}
		}
	}
	for key := range openAPIParameterExpectations {
		if !seen[key] {
			t.Errorf("%s: parameter expectation has no matching operation", key)
		}
	}
}

func assertParameter(t *testing.T, key, name string, param openAPIParameter, want parameterExpectation) {
	t.Helper()
	if param.In != want.in {
		t.Errorf("%s %s: in = %q, want %q", key, name, param.In, want.in)
	}
	if param.Schema.Type != want.typ {
		t.Errorf("%s %s: type = %q, want %q", key, name, param.Schema.Type, want.typ)
	}
	if param.Required != want.required {
		t.Errorf("%s %s: required = %v, want %v", key, name, param.Required, want.required)
	}
	assertOptionalNumber(t, key+" "+name+" minimum", param.Schema.Minimum, want.minimum)
	assertOptionalNumber(t, key+" "+name+" maximum", param.Schema.Maximum, want.maximum)
	if fmt.Sprint(param.Schema.Default) != fmt.Sprint(want.def) {
		t.Errorf("%s %s: default = %v, want %v", key, name, param.Schema.Default, want.def)
	}
}

func assertOptionalNumber(t *testing.T, where string, got, want *float64) {
	t.Helper()
	switch {
	case got == nil && want == nil:
	case got == nil || want == nil:
		t.Errorf("%s: got %v, want %v", where, got, want)
	case *got != *want:
		t.Errorf("%s: got %v, want %v", where, *got, *want)
	}
}

func float64Ptr(value float64) *float64 { return &value }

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
