package tests

import (
	"strings"
	"testing"
)

// TestGAPolishGates keeps the p37 GA polish work pinned to the release tooling:
// alert lifecycle regression gates, OpenAPI/implementation sync, and the
// signed-off acceptance report.
func TestGAPolishGates(t *testing.T) {
	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"alert-lifecycle-e2e:",
		"-run TestLifecycleEndToEnd -v ./internal/alerts",
		"docs-consistency:",
		"ga-acceptance: lint security-scan alert-lifecycle-e2e docs-consistency",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	ci := readFile(t, ".github/workflows/ci.yml")
	for _, want := range []string{
		"make alert-lifecycle-e2e",
		"make docs-consistency",
	} {
		if !strings.Contains(ci, want) {
			t.Errorf(".github/workflows/ci.yml does not run %q", want)
		}
	}

	spec := readFile(t, "docs/openapi.yaml")
	for _, want := range []string{
		"agentHeader:",
		"name: X-CW-Agent",
		"agentHeader: []",
		"examples: [\"2026-12-13T00:00:00Z\", \"2026-12-13\"]",
		"enum: [ok, failed, skipped, pending]",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("docs/openapi.yaml is missing %q", want)
		}
	}

	for _, test := range []struct {
		file string
		want []string
	}{
		{"internal/api/openapi_test.go", []string{
			"func TestOpenAPIAuditTimeParametersAllowDateOnly",
			"does not define the agentHeader security scheme",
			"X-CW-Agent",
		}},
		{"internal/api/admin_test.go", []string{
			"func TestAdminResponsesUseEmptyArraysForMissingGrants",
			"grants serialized as null",
		}},
	} {
		source := readFile(t, test.file)
		for _, want := range test.want {
			if !strings.Contains(source, want) {
				t.Errorf("%s is missing %q", test.file, want)
			}
		}
	}
}

// TestGAPolishDocsAndReport ensures the GA-facing changelog and release notes
// point readers at the p37 regression evidence instead of only CI logs.
func TestGAPolishDocsAndReport(t *testing.T) {
	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p37",
		"X-CW-Agent",
		"docs/acceptance/p37-ga-polish.md",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	notes := readFile(t, "docs/RELEASE-NOTES-GA.md")
	for _, want := range []string{
		"p29–p37",
		"p37",
		"acceptance/p37-ga-polish.md",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("docs/RELEASE-NOTES-GA.md is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	if !strings.Contains(checklist, "docs/acceptance/p37-ga-polish.md") {
		t.Error("RELEASE-CHECKLIST.md does not link the p37 acceptance report")
	}

	report := readFile(t, "docs/acceptance/p37-ga-polish.md")
	for _, want := range []string{
		"# p37 GA polish 验收报告",
		"p37-ga-polish",
		"alert-lifecycle-e2e",
		"docs-consistency",
		"X-CW-Agent",
		"YYYY-MM-DD",
		"grants",
		"已知限制",
		"签字",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("p37 acceptance report is missing %q", want)
		}
	}
}
