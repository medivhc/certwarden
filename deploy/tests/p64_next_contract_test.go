package tests

import (
	"regexp"
	"strings"
	"testing"
)

// TestP64NextContract locks the p64-next closure of contract-audit R4: JSON
// request bodies must carry Content-Type: application/json before decoding.
func TestP64NextContract(t *testing.T) {
	source := readFile(t, "internal/api/agent.go")
	for _, want := range []string{
		"mime.ParseMediaType(contentType)",
		`mediaType != "application/json"`,
		"Content-Type must be application/json",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("internal/api/agent.go is missing %q", want)
		}
	}

	apiTests := readFile(t, "internal/api/content_type_test.go")
	for _, want := range []string{
		"TestDecodeJSONRequiresJSONContentType",
		"TestJSONEndpointsRejectNonJSONContentType",
		"application/json; charset=utf-8",
		"Content-Type must be application/json",
	} {
		if !strings.Contains(apiTests, want) {
			t.Errorf("internal/api/content_type_test.go is missing %q", want)
		}
	}
	integrationTests := readFile(t, "internal/integration/content_type_test.go")
	for _, want := range []string{
		"TestAgentEnrollRejectsNonJSONContentType",
		"http.StatusCreated",
		"application/x-www-form-urlencoded",
	} {
		if !strings.Contains(integrationTests, want) {
			t.Errorf("internal/integration/content_type_test.go is missing %q", want)
		}
	}

	audit := readFile(t, "docs/contract-audit.md")
	if strings.Contains(audit, "- **R4 请求 Content-Type 未强制**") {
		t.Error("docs/contract-audit.md still lists R4 as an open risk")
	}
	for _, want := range []string{
		"**R4（p64 已修复）请求 Content-Type 强制**",
		"TestDecodeJSONRequiresJSONContentType",
		"TestAgentEnrollRejectsNonJSONContentType",
	} {
		if !strings.Contains(audit, want) {
			t.Errorf("docs/contract-audit.md is missing %q", want)
		}
	}

	design := readFile(t, "docs/DESIGN.md")
	for _, want := range []string{
		"Content-Type: application/json",
		"Content-Type must be application/json",
	} {
		if !strings.Contains(design, want) {
			t.Errorf("docs/DESIGN.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"（p64-next）",
		"(docs/acceptance/p64-next.md)",
		"mime.ParseMediaType",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"docs/acceptance/p63-next.md",
		"docs/acceptance/p64-next.md",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p64-next.md")
	refs := regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`).FindAllString(acceptance, -1)
	if len(refs) < 4 {
		t.Fatalf("docs/acceptance/p64-next.md cites only %d tests: %v", len(refs), refs)
	}
	defined := definedGoTests(t)
	seen := map[string]bool{}
	for _, name := range refs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !defined[name] {
			t.Errorf("docs/acceptance/p64-next.md cites %s, which is not defined in any *_test.go", name)
		}
	}
}
