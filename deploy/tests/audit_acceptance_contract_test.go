package tests

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestAuditDocsAndOpenAPIMatchImplementation keeps the admin audit product
// surface aligned: every action recorded by AdminAPI.audit must appear in the
// CLI reference and the acceptance report, and the OpenAPI operation must keep
// its filters plus the array-shaped entries list.
func TestAuditDocsAndOpenAPIMatchImplementation(t *testing.T) {
	admin := readFile(t, "internal/api/admin.go")
	cli := readFile(t, "docs/CLI.md")
	spec := readFile(t, "docs/openapi.yaml")
	report := readFile(t, "docs/ACCEPTANCE-AUDIT.md")

	actions := recordedAuditActions(t, admin)
	if len(actions) < 8 {
		t.Fatalf("found %d audit actions, want at least 8: %v", len(actions), actions)
	}
	for _, action := range actions {
		if !strings.Contains(cli, "`"+action+"`") {
			t.Errorf("docs/CLI.md does not document audit action %q", action)
		}
		if !strings.Contains(report, "`"+action+"`") {
			t.Errorf("docs/ACCEPTANCE-AUDIT.md does not cover audit action %q", action)
		}
	}

	start := strings.Index(spec, "  /v1/admin/audit:")
	if start < 0 {
		t.Fatal("docs/openapi.yaml is missing the /v1/admin/audit path")
	}
	end := strings.Index(spec[start:], "  /v1/admin/providers:")
	if end < 0 {
		t.Fatal("docs/openapi.yaml is missing the path after /v1/admin/audit")
	}
	operation := spec[start : start+end]
	for _, want := range []string{
		"name: since", "name: until", "name: actor", "name: action",
		"name: target", "name: limit", "AuditList", `"400"`, `"500"`, `"503"`,
	} {
		if !strings.Contains(operation, want) {
			t.Errorf("docs/openapi.yaml audit operation is missing %q", want)
		}
	}

	schemaStart := strings.Index(spec, "    AuditList:")
	if schemaStart < 0 {
		t.Fatal("docs/openapi.yaml is missing the AuditList schema")
	}
	schemaEnd := strings.Index(spec[schemaStart:], "    AuditEntry:")
	if schemaEnd < 0 {
		t.Fatal("docs/openapi.yaml is missing the AuditEntry schema after AuditList")
	}
	schema := spec[schemaStart : schemaStart+schemaEnd]
	for _, want := range []string{
		"required: [entries, count]",
		"entries:",
		"type: array",
	} {
		if !strings.Contains(schema, want) {
			t.Errorf("OpenAPI AuditList schema is missing %q", want)
		}
	}

	for _, want := range []string{
		"warden-server audit",
		"--json",
		"GET /v1/admin/audit",
		"append-only",
		"entries",
		"[]",
		"残留风险",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("docs/ACCEPTANCE-AUDIT.md is missing %q", want)
		}
	}
}

// recordedAuditActions extracts the literal action names passed to
// AdminAPI.audit, including the conditional order.continue/order.cancel pair.
func recordedAuditActions(t *testing.T, source string) []string {
	t.Helper()
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`a\.audit\(r, "([^"]+)"`),
		regexp.MustCompile(`action (?:=|:=) "(order\.[^"]+)"`),
	}
	seen := make(map[string]bool)
	var actions []string
	for _, pattern := range patterns {
		for _, match := range pattern.FindAllStringSubmatch(source, -1) {
			if !seen[match[1]] {
				seen[match[1]] = true
				actions = append(actions, match[1])
			}
		}
	}
	sort.Strings(actions)
	return actions
}
