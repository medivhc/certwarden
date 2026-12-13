package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP30OpsDrillWalkthrough locks the scripted desktop walkthrough to the
// operator entry points and the committed execution record. The walkthrough
// must stay executable, reachable from make/docs, and keep covering the
// quick / skip / failure matrix that was previously re-run by hand.
func TestP30OpsDrillWalkthrough(t *testing.T) {
	const scriptPath = "scripts/ops-drill-walkthrough.sh"
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"quick",
		"skip-bench",
		"bench-only",
		"failure-path",
		"--skip-bench",
		"--skip-alert",
		"--skip-rotation",
		"--keep",
		"docs/acceptance/p30-ops-drill-walkthrough.md",
		"produced no metrics",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("%s is missing %q", scriptPath, want)
		}
	}
	info, err := os.Stat(filepath.Join(repoRoot, scriptPath))
	if err != nil {
		t.Fatalf("stat %s: %v", scriptPath, err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("%s is not executable", scriptPath)
	}

	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"ops-drill-walkthrough:",
		"bash scripts/ops-drill-walkthrough.sh",
		"ops-drill-walkthrough",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	runbook := readFile(t, "docs/RUNBOOK.md")
	for _, want := range []string{
		"### 6.7 演练 SOP（一键）",
		"scripts/ops-drill-walkthrough.sh",
		"docs/acceptance/p30-ops-drill-walkthrough.md",
		"200/16",
		"produced no metrics",
		"skipped",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/RUNBOOK.md is missing %q", want)
		}
	}

	for _, file := range []string{"README.md", "docs/drill.md", "deploy/README.md"} {
		if !strings.Contains(readFile(t, file), "ops-drill") {
			t.Errorf("%s does not mention the ops drill", file)
		}
	}
	if !strings.Contains(readFile(t, "docs/drill.md"), "ops-drill-walkthrough.sh") {
		t.Error("docs/drill.md does not link the scripted walkthrough")
	}

	record := readFile(t, "docs/acceptance/p30-ops-drill-walkthrough.md")
	for _, want := range []string{
		"# P30 ops drill 桌面走查执行记录",
		"## 1. 走查步骤",
		"quick-artifacts",
		"skip-bench-cleanup",
		"bench-only",
		"failure-path",
		"produced no metrics",
		"scripts/ops-drill-walkthrough.sh",
	} {
		if !strings.Contains(record, want) {
			t.Errorf("docs/acceptance/p30-ops-drill-walkthrough.md is missing %q", want)
		}
	}
}
