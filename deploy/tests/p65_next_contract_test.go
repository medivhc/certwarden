package tests

import (
	"regexp"
	"strings"
	"testing"
)

// TestP65NextContract locks the p65-next closure of contract-audit R1 and R3:
// router fallbacks emit JSON error envelopes and OpenAPI declares the 1 MiB
// request-body bound on every JSON body operation.
func TestP65NextContract(t *testing.T) {
	routes := readFile(t, "internal/api/routes.go")
	for _, want := range []string{
		"type jsonErrorMux struct",
		"http.StatusMethodNotAllowed",
		"protocol.CodeMethodNotAllowed",
		`w.Header().Set("Allow", allow)`,
		"m.mux.ServeHTTP(w, r)",
	} {
		if !strings.Contains(routes, want) {
			t.Errorf("internal/api/routes.go is missing %q", want)
		}
	}

	agentSource := readFile(t, "internal/api/agent.go")
	for _, want := range []string{
		"if r.ContentLength > maxJSONBody",
		"request body is too large",
	} {
		if !strings.Contains(agentSource, want) {
			t.Errorf("internal/api/agent.go is missing %q", want)
		}
	}

	protocolSource := readFile(t, "pkg/protocol/protocol.go")
	if !strings.Contains(protocolSource, `CodeMethodNotAllowed   ErrorCode = "method_not_allowed"`) {
		t.Error("pkg/protocol/protocol.go is missing CodeMethodNotAllowed")
	}

	openapi := readFile(t, "docs/openapi.yaml")
	if got := strings.Count(openapi, "\n      x-max-body-bytes: 1048576\n"); got != 12 {
		t.Errorf("docs/openapi.yaml declares x-max-body-bytes %d times, want 12", got)
	}
	if !strings.Contains(openapi, "- method_not_allowed") {
		t.Error("docs/openapi.yaml APIError enum is missing method_not_allowed")
	}
	if !strings.Contains(openapi, "404 `not_found`") || !strings.Contains(openapi, "405 `method_not_allowed`") {
		t.Error("docs/openapi.yaml description does not document JSON 404/405 fallbacks")
	}

	for _, file := range []string{
		"internal/api/router_errors_test.go",
		"internal/api/body_limit_test.go",
		"internal/api/openapi_body_limit_test.go",
	} {
		body := readFile(t, file)
		switch file {
		case "internal/api/router_errors_test.go":
			for _, want := range []string{
				"TestRouterFallbackErrorsUseErrorEnvelope",
				"protocol.CodeMethodNotAllowed",
				"Content-Type",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s is missing %q", file, want)
				}
			}
		case "internal/api/body_limit_test.go":
			for _, want := range []string{
				"TestDecodeJSONEnforcesBodySizeLimit",
				"panicReader",
				"ContentLength = -1",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s is missing %q", file, want)
				}
			}
		case "internal/api/openapi_body_limit_test.go":
			for _, want := range []string{
				"TestOpenAPIBodyLimitContract",
				"x-max-body-bytes",
				"maxJSONBody",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s is missing %q", file, want)
				}
			}
		}
	}

	audit := readFile(t, "docs/contract-audit.md")
	if strings.Contains(audit, "- **R1 自动 405/404 未入契约**") ||
		strings.Contains(audit, "- **R3 请求体大小未入契约**") {
		t.Error("docs/contract-audit.md still lists R1 or R3 as an open risk")
	}
	for _, want := range []string{
		"**R1（p65 已修复）自动 405/404 未入契约**",
		"**R3（p65 已修复）请求体大小未入契约**",
		"TestRouterFallbackErrorsUseErrorEnvelope",
		"TestOpenAPIBodyLimitContract",
		"TestDecodeJSONEnforcesBodySizeLimit",
	} {
		if !strings.Contains(audit, want) {
			t.Errorf("docs/contract-audit.md is missing %q", want)
		}
	}

	design := readFile(t, "docs/DESIGN.md")
	for _, want := range []string{
		"| 405 | `method_not_allowed` |",
		"CodeMethodNotAllowed",
		"x-max-body-bytes: 1048576",
	} {
		if !strings.Contains(design, want) {
			t.Errorf("docs/DESIGN.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"（p65-next）",
		"(docs/acceptance/p65-next.md)",
		"method_not_allowed",
		"x-max-body-bytes",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"docs/acceptance/p64-next.md",
		"docs/acceptance/p65-next.md",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p65-next.md")
	refs := regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`).FindAllString(acceptance, -1)
	if len(refs) < 5 {
		t.Fatalf("docs/acceptance/p65-next.md cites only %d tests: %v", len(refs), refs)
	}
	defined := definedGoTests(t)
	seen := map[string]bool{}
	for _, name := range refs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !defined[name] {
			t.Errorf("docs/acceptance/p65-next.md cites %s, which is not defined in any *_test.go", name)
		}
	}
}
