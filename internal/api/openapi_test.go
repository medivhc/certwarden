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
	Paths      map[string]map[string]openAPIOperation `yaml:"paths"`
	Components openAPIComponents                      `yaml:"components"`
}

type openAPIComponents struct {
	Parameters map[string]openAPIParameter `yaml:"parameters"`
}

type openAPIOperation struct {
	OperationID string                `yaml:"operationId"`
	Summary     string                `yaml:"summary"`
	Security    []map[string][]string `yaml:"security"`
	Parameters  []openAPIParameter    `yaml:"parameters"`
	Responses   map[string]any        `yaml:"responses"`
}

// openAPIParameter handles both inline parameters and `$ref` entries pointing
// at components.parameters. Shared path parameters are refs in the spec, so the
// contract test has to resolve them to see name/in.
type openAPIParameter struct {
	Name string `yaml:"name"`
	In   string `yaml:"in"`
	Ref  string `yaml:"$ref"`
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
		if !info.auth && hasSecurityScheme(op.Security, "agentBearer") {
			t.Errorf("route %s is public but OpenAPI operation requires agentBearer", key)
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

func hasSuccessOrReservedResponse(responses map[string]any) bool {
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

func responseCodes(responses map[string]any) []string {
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
