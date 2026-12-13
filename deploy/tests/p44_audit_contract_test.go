package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP44ReleaseAuditClosure keeps the P43 backup-corruption drill and its
// release-process wiring from regressing. The drill proves the failure path;
// this test proves the drill reports failures correctly and that release
// operators are still told to run it.
func TestP44ReleaseAuditClosure(t *testing.T) {
	script := readFile(t, "scripts/drill-backup-corruption.sh")
	for _, want := range []string{
		"expected exit 1 for a rejected archive",
		`"$run/restore-ok.exit"`,
		`"$run/restore-force-ok.exit"`,
		`assert_ok_json "$run/restore-force-ok.json"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("scripts/drill-backup-corruption.sh is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make backup-corruption-drill",
		"backup-corruption-drill report",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	release := readFile(t, "docs/RELEASE.md")
	if !strings.Contains(release, "make backup-corruption-drill") {
		t.Error("docs/RELEASE.md does not list make backup-corruption-drill")
	}

	runbook := readFile(t, "docs/runbook-backup-corruption.md")
	for _, want := range []string{
		"退出 2",
		"*.exit",
		"场景 1",
		"场景 6",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/runbook-backup-corruption.md is missing %q", want)
		}
	}

	for _, doc := range []string{
		"docs/acceptance/p44-ops-iteration.md",
		"internal/api/openapi_spotcheck_test.go",
	} {
		if _, err := os.Stat(filepath.Join(repoRoot, doc)); err != nil {
			t.Errorf("missing p44 artifact %s: %v", doc, err)
		}
	}
	acceptance := readFile(t, "docs/acceptance/p44-ops-iteration.md")
	for _, want := range []string{
		"备份损坏演练执行结果",
		"OpenAPI 契约抽查（5 个端点）",
		"TestOpenAPISpotCheckP44",
		"5/5",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("docs/acceptance/p44-ops-iteration.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	unreleased := sectionBefore(changelog, "## [v1.0.0]", t)
	for _, want := range []string{
		"备份损坏演练闭环与 OpenAPI 抽查（p44）",
		"docs/acceptance/p44-ops-iteration.md",
	} {
		if !strings.Contains(unreleased, want) {
			t.Errorf("CHANGELOG Unreleased is missing %q", want)
		}
	}
}
