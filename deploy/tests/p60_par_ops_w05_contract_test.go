package tests

import (
	"regexp"
	"strings"
	"testing"
)

// TestP60ParOpsW05Contract locks the optional backup freshness check in
// warden-server check: code, help, CLI/RUNBOOK docs, changelog index, and the
// acceptance report must stay aligned.
func TestP60ParOpsW05Contract(t *testing.T) {
	check := readFile(t, "cmd/warden-server/check.go")
	for _, want := range []string{
		`fs.String("backup-dir"`,
		`fs.Duration("backup-max-age"`,
		"defaultCheckBackupMaxAge",
		"func (r *checkReport) checkBackupHealth(",
		`"backups"`,
		`json:"backup,omitempty"`,
		`json:"latest_file,omitempty"`,
		`json:"fresh"`,
		`.tar.gz.age`,
		"checkBackup()",
		"finishAux()",
	} {
		if !strings.Contains(check, want) {
			t.Errorf("cmd/warden-server/check.go is missing %q", want)
		}
	}
	if strings.Contains(check, "Json:\"backup") {
		t.Error("unexpected malformed JSON tag in check.go")
	}

	help := readFile(t, "cmd/warden-server/help.go")
	for _, want := range []string{"--backup-dir", "--backup-max-age", "advisory backups check"} {
		if !strings.Contains(help, want) {
			t.Errorf("cmd/warden-server/help.go is missing %q", want)
		}
	}

	cli := readFile(t, "docs/CLI.md")
	for _, want := range []string{
		"--backup-dir",
		"--backup-max-age",
		"summary.backup",
		"| `backups` |",
		"默认不访问备份目录",
	} {
		if !strings.Contains(cli, want) {
			t.Errorf("docs/CLI.md is missing %q", want)
		}
	}
	if strings.Contains(cli, "`check` 是 `doctor` 的只读巡检补充：不需要 master key、备份目录或运行中的") {
		t.Error("docs/CLI.md still claims check never uses a backup directory")
	}

	runbook := readFile(t, "docs/RUNBOOK.md")
	for _, want := range []string{"--backup-dir", "--backup-max-age"} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/RUNBOOK.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"（p60-par-ops-w05）",
		"(docs/acceptance/p60-par-ops-w05.md)",
		"--backup-dir",
		"--backup-max-age",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p60-par-ops-w05.md")
	refs := regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`).FindAllString(acceptance, -1)
	if len(refs) < 8 {
		t.Fatalf("docs/acceptance/p60-par-ops-w05.md cites only %d tests: %v", len(refs), refs)
	}
	defined := definedGoTests(t)
	for name := range distinctStrings(refs) {
		if !defined[name] {
			t.Errorf("docs/acceptance/p60-par-ops-w05.md cites %s, which is not defined in any *_test.go", name)
		}
	}
}

func distinctStrings(in []string) map[string]struct{} {
	out := make(map[string]struct{}, len(in))
	for _, value := range in {
		out[value] = struct{}{}
	}
	return out
}
