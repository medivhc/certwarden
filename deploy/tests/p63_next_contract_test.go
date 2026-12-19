package tests

import (
	"regexp"
	"strings"
	"testing"
)

// TestP63NextContract locks the p63-next closure of contract-audit R5: agent
// reports must enforce required fields and match the stored certificate
// version fingerprint before persistence.
func TestP63NextContract(t *testing.T) {
	service := readFile(t, "internal/distribution/service.go")
	for _, want := range []string{
		"fingerprint_sha256 is required",
		"installed_at is required",
		"certificate version %d is unknown",
		"fingerprint_sha256 does not match certificate version %d",
		"store.ListVersions(ctx, report.CertificateID)",
		"strings.ToLower(strings.TrimSpace(report.FingerprintSHA256))",
	} {
		if !strings.Contains(service, want) {
			t.Errorf("internal/distribution/service.go is missing %q", want)
		}
	}
	if strings.Contains(service, "report.InstalledAt = now") {
		t.Error("internal/distribution/service.go still defaults missing installed_at to now")
	}

	testBody := readFile(t, "internal/integration/agent_report_validation_test.go")
	for _, want := range []string{
		"TestAgentReportRequiresContractFieldsAndVersionFingerprintMatch",
		"distribution.ErrBadRequest",
		"protocol.CodeBadRequest",
		"httpErr.StatusCode != 400",
		"len(reports) != 0",
		"stored fingerprint",
	} {
		if !strings.Contains(testBody, want) {
			t.Errorf("internal/integration/agent_report_validation_test.go is missing %q", want)
		}
	}

	audit := readFile(t, "docs/contract-audit.md")
	if strings.Contains(audit, "**R5 `AgentReport` 服务端较宽松**") {
		t.Error("docs/contract-audit.md still lists R5 as an open risk")
	}
	for _, want := range []string{
		"**R5（p63 已修复）`AgentReport` 服务端校验缺失**",
		"TestAgentReportRequiresContractFieldsAndVersionFingerprintMatch",
	} {
		if !strings.Contains(audit, want) {
			t.Errorf("docs/contract-audit.md is missing %q", want)
		}
	}

	design := readFile(t, "docs/DESIGN.md")
	for _, want := range []string{
		"`fingerprint_sha256`",
		"不写入报告、不更新 agent 的 last_seen",
	} {
		if !strings.Contains(design, want) {
			t.Errorf("docs/DESIGN.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"（p63-next）",
		"(docs/acceptance/p63-next.md)",
		"installed_at",
		"该版本指纹一致",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p63-next.md")
	refs := regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`).FindAllString(acceptance, -1)
	if len(refs) < 6 {
		t.Fatalf("docs/acceptance/p63-next.md cites only %d tests: %v", len(refs), refs)
	}
	defined := definedGoTests(t)
	seen := map[string]bool{}
	for _, name := range refs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !defined[name] {
			t.Errorf("docs/acceptance/p63-next.md cites %s, which is not defined in any *_test.go", name)
		}
	}
}
