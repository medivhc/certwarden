package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP43ReleaseAudit keeps the p40–p42 release audit reproducible: the merge
// window, CHANGELOG entries and acceptance reports must stay linked, and the
// new backup-corruption drill must remain documented and executable.
func TestP43ReleaseAudit(t *testing.T) {
	changelog := readFile(t, "CHANGELOG.md")
	unreleased := sectionBefore(changelog, "## [v1.0.0]", t)
	for _, want := range []string{
		"看板与 telemetry 对账（p42）",
		"到期看板接线（p41）",
		"docs/acceptance/p42-ops-iter.md",
		"docs/acceptance/p41-ops-dashboard.md",
		"docs/acceptance/p40-ops-iter.md",
		"发布审计与备份损坏演练（p43）",
		"docs/acceptance/p43-release-audit.md",
	} {
		if !strings.Contains(unreleased, want) {
			t.Errorf("CHANGELOG Unreleased is missing %q", want)
		}
	}

	for _, doc := range []string{
		"docs/acceptance/p40-ops-iter.md",
		"docs/acceptance/p41-ops-dashboard.md",
		"docs/acceptance/p42-ops-iter.md",
		"docs/acceptance/p43-release-audit.md",
		"docs/runbook-backup-corruption.md",
	} {
		if _, err := os.Stat(filepath.Join(repoRoot, doc)); err != nil {
			t.Errorf("missing audit/drill document %s: %v", doc, err)
		}
	}

	script := filepath.Join(repoRoot, "scripts", "drill-backup-corruption.sh")
	info, err := os.Stat(script)
	if err != nil {
		t.Fatalf("missing backup-corruption drill script: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Error("scripts/drill-backup-corruption.sh is not executable")
	}

	drill := readFile(t, "docs/drill.md")
	for _, want := range []string{
		"scripts/drill-backup-corruption.sh",
		"make backup-corruption-drill",
		"备份归档损坏",
	} {
		if !strings.Contains(drill, want) {
			t.Errorf("docs/drill.md is missing %q", want)
		}
	}

	runbook := readFile(t, "docs/RUNBOOK.md")
	for _, want := range []string{
		"### 6.8 备份归档损坏",
		"runbook-backup-corruption.md",
		"make backup-corruption-drill",
		"备份归档损坏",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/RUNBOOK.md is missing %q", want)
		}
	}

	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"backup-corruption-drill:",
		"scripts/drill-backup-corruption.sh",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	preRelease := readFile(t, "deploy/pre-release-check.sh")
	for _, want := range []string{
		`"$repo/deploy" "$repo/scripts"`,
		"all deploy/*.sh and scripts/*.sh files are executable",
	} {
		if !strings.Contains(preRelease, want) {
			t.Errorf("deploy/pre-release-check.sh is missing %q", want)
		}
	}

	page := readFile(t, "docs/runbook-backup-corruption.md")
	for _, want := range []string{
		"make backup-corruption-drill",
		"restore-drill",
		"restore --force",
		"pre-restore",
		"expands beyond",
		"RUNBOOK.md#68-备份归档损坏",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("docs/runbook-backup-corruption.md is missing %q", want)
		}
	}
}

// sectionBefore returns the text before marker, failing when the marker is
// missing so a CHANGELOG heading rename cannot silently weaken the audit.
func sectionBefore(body, marker string, t *testing.T) string {
	t.Helper()
	at := strings.Index(body, marker)
	if at < 0 {
		t.Fatalf("CHANGELOG is missing marker %q", marker)
	}
	return body[:at]
}
