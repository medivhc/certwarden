package tests

import (
	"regexp"
	"strings"
	"testing"
)

// TestP61NextContract locks the p61-next closure of contract-audit R2: the API
// must map wrapped ACME/DNS availability errors onto the documented 503 codes.
func TestP61NextContract(t *testing.T) {
	respond := readFile(t, "internal/api/respond.go")
	for _, want := range []string{
		"acme.ErrCAUnavailable",
		"protocol.CodeCAUnavailable",
		"dns.ErrProviderNotFound",
		"protocol.CodeDNSUnavailable",
		"func isUpstreamUnavailable(",
		"http.StatusServiceUnavailable",
		"errors.Is(",
	} {
		if !strings.Contains(respond, want) {
			t.Errorf("internal/api/respond.go is missing %q", want)
		}
	}

	admin := readFile(t, "internal/api/admin.go")
	if got := strings.Count(admin, "isUpstreamUnavailable(err)"); got < 4 {
		t.Errorf("internal/api/admin.go has %d upstream error mappings, want at least 4 (create/continue/renew/revoke)", got)
	}

	for _, path := range []string{
		"internal/api/respond_test.go",
		"internal/api/admin_upstream_errors_test.go",
	} {
		body := readFile(t, path)
		if !strings.Contains(body, "CodeCAUnavailable") || !strings.Contains(body, "CodeDNSUnavailable") {
			t.Errorf("%s does not assert both upstream error codes", path)
		}
	}

	audit := readFile(t, "docs/contract-audit.md")
	if strings.Contains(audit, "**R2 预留错误码未发射**") {
		t.Error("docs/contract-audit.md still lists R2 as an open risk")
	}
	for _, want := range []string{"**R2（p61 已修复）", "TestWriteServiceErrorMapsUpstreamAvailability"} {
		if !strings.Contains(audit, want) {
			t.Errorf("docs/contract-audit.md is missing %q", want)
		}
	}

	design := readFile(t, "docs/DESIGN.md")
	if strings.Contains(design, "预留 code；当前管理面 503 主要用于未配置子系统") {
		t.Error("docs/DESIGN.md still calls the 503 upstream codes reserved")
	}
	if !strings.Contains(design, "acme.ErrCAUnavailable") {
		t.Error("docs/DESIGN.md error table does not document the ACME mapping")
	}

	faq := readFile(t, "docs/FAQ.md")
	for _, want := range []string{"dns_unavailable", "ca_unavailable"} {
		if !strings.Contains(faq, want) {
			t.Errorf("docs/FAQ.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"（p61-next）",
		"(docs/acceptance/p61-next.md)",
		"ca_unavailable",
		"dns_unavailable",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p61-next.md")
	refs := regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`).FindAllString(acceptance, -1)
	if len(refs) < 6 {
		t.Fatalf("docs/acceptance/p61-next.md cites only %d tests: %v", len(refs), refs)
	}
	defined := definedGoTests(t)
	seen := map[string]bool{}
	for _, name := range refs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !defined[name] {
			t.Errorf("docs/acceptance/p61-next.md cites %s, which is not defined in any *_test.go", name)
		}
	}
}
