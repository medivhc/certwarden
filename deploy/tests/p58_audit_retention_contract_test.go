package tests

import (
	"regexp"
	"strings"
	"testing"
)

// TestP58AuditRetentionContract locks the p58 audit retention surface:
// docs/CLI.md and help must document export/prune with the dry-run guard,
// acceptance evidence must cite resolvable tests, and the CLI/store must keep
// the bounded retention operations wired.
func TestP58AuditRetentionContract(t *testing.T) {
	cli := readFile(t, "docs/CLI.md")
	for _, want := range []string{
		"audit export --out FILE",
		"audit prune --older-than DURATION|TIME [--apply]",
		"JSON Lines",
		"SHA-256",
		"dry-run",
		"--apply",
		`"dry_run"`,
		"`deleted`",
	} {
		if !strings.Contains(cli, want) {
			t.Errorf("docs/CLI.md is missing %q", want)
		}
	}

	help := readFile(t, "cmd/warden-server/help.go")
	for _, want := range []string{
		"audit export --out FILE",
		"audit prune --older-than DURATION|TIME [--apply]",
		"JSON Lines",
		"--older-than",
		"--apply",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("cmd/warden-server/help.go is missing %q", want)
		}
	}

	impl := readFile(t, "cmd/warden-server/audit.go")
	for _, want := range []string{
		"st.ExportAudit(",
		"st.CountAuditBefore(",
		"st.PruneAudit(",
		"DryRun:    !*apply",
		"os.Rename(",
	} {
		if !strings.Contains(impl, want) {
			t.Errorf("cmd/warden-server/audit.go is missing %q", want)
		}
	}

	storeImpl := readFile(t, "internal/store/audit.go")
	for _, want := range []string{
		"func (s *SQLiteStore) ExportAudit(",
		"func (s *SQLiteStore) CountAuditBefore(",
		"func (s *SQLiteStore) PruneAudit(",
		"DELETE FROM audit_log WHERE at < ?",
	} {
		if !strings.Contains(storeImpl, want) {
			t.Errorf("internal/store/audit.go is missing %q", want)
		}
	}

	report := readFile(t, "docs/ACCEPTANCE-AUDIT.md")
	for _, want := range []string{
		"R3（p58 已修复）",
		"TestAuditExportWritesJSONLReportAndChecksum",
		"TestAuditPruneDryRunAndApply",
		"p58-audit-retention.md",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("docs/ACCEPTANCE-AUDIT.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p58-audit-retention.md")
	refs := regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`).FindAllString(acceptance, -1)
	if len(refs) < 8 {
		t.Fatalf("docs/acceptance/p58-audit-retention.md cites only %d tests: %v", len(refs), refs)
	}
	defined := definedGoTests(t)
	seen := map[string]bool{}
	for _, name := range refs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !defined[name] {
			t.Errorf("docs/acceptance/p58-audit-retention.md cites %s, which is not defined in any *_test.go", name)
		}
	}
	changelog := readFile(t, "CHANGELOG.md")
	if !strings.Contains(changelog, "p58-audit-retention") {
		t.Error("CHANGELOG.md does not mention p58-audit-retention")
	}
	if !strings.Contains(changelog, "docs/acceptance/p58-audit-retention.md") {
		t.Error("CHANGELOG.md does not link docs/acceptance/p58-audit-retention.md")
	}
}
