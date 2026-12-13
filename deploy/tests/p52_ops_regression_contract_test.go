package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP52OpsRegressionScriptContract locks the one-command post-GA regression:
// the script, the Makefile target, and the operator docs must move together.
func TestP52OpsRegressionScriptContract(t *testing.T) {
	const scriptPath = "deploy/tests/post-ga-ops-regression.sh"
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"set -euo pipefail",
		"OPS_REGRESSION_PROFILE",
		"OPS_REGRESSION_REPORT_DIR",
		"OPS_REGRESSION_SKIP_BENCH",
		"OPS_REGRESSION_SKIP_DRILL",
		"OPS_REGRESSION_JSON",
		"--skip-drill",
		"--bench",
		"--profile",
		"alert-lifecycle",
		"telemetry-contract",
		"drill-automation",
		"TestLifecycle",
		"./internal/telemetry ./deploy/prometheus ./deploy/tests",
		"deploy/ops-drill.sh",
		"assert ops-drill.json ok=true",
		"ops-regression.json",
		"ops-regression.md",
		`if [ "$status" = "failed" ]; then`,
		"record \"drill-automation\" \"deploy/ops-drill.sh --profile $profile\" skipped",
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
		"OPS_REGRESSION_PROFILE ?= quick",
		"OPS_REGRESSION_FLAGS ?=",
		"ops-regression:",
		"deploy/tests/post-ga-ops-regression.sh",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}
}

// TestP52OpsRegressionDocsContract keeps the runbook procedure and the
// telemetry comment aligned with the executable regression.
func TestP52OpsRegressionDocsContract(t *testing.T) {
	runbook := readFile(t, "docs/RUNBOOK.md")
	for _, want := range []string{
		"### 3.2 每月 post-GA 运维回归（`make ops-regression`）",
		"make ops-regression",
		"OPS_REGRESSION_FLAGS=--bench",
		"--skip-drill",
		"alert-lifecycle",
		"telemetry-contract",
		"drill-automation",
		"make ga-acceptance",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/RUNBOOK.md is missing %q", want)
		}
	}

	telemetry := readFile(t, "docs/TELEMETRY.md")
	for _, want := range []string{
		"### 7.1 每月回归中的 telemetry 检查",
		"telemetry-contract",
		"./internal/telemetry ./deploy/prometheus ./deploy/tests",
	} {
		if !strings.Contains(telemetry, want) {
			t.Errorf("docs/TELEMETRY.md is missing %q", want)
		}
	}
}

// TestP52AcceptanceAndChangelog requires the iteration to be discoverable from
// the changelog and backed by an acceptance report that states the baseline,
// the gates, and the regression command.
func TestP52AcceptanceAndChangelog(t *testing.T) {
	unreleased := sectionBetween(t, readFile(t, "CHANGELOG.md"), "## [Unreleased]", "## [v")
	for _, section := range []string{"### Added", "### Fixed"} {
		body := sectionBetween(t, unreleased, section, "### ")
		if body == "" {
			t.Errorf("CHANGELOG [Unreleased] has no %s section", section)
			continue
		}
		if !strings.Contains(body, "（p52-ops-iter）") {
			t.Errorf("CHANGELOG %s is missing a （p52-ops-iter） entry", section)
		}
		if !strings.Contains(body, "(docs/acceptance/p52-ops-iter.md)") {
			t.Errorf("CHANGELOG %s （p52-ops-iter） entry does not link the acceptance report", section)
		}
	}

	doc := readFile(t, "docs/acceptance/p52-ops-iter.md")
	for _, want := range []string{
		"01381a9",
		"go build ./...",
		"go vet ./...",
		"go test ./... -count=1",
		"make docs-consistency",
		"make ops-regression",
		"alert-lifecycle",
		"telemetry-contract",
		"drill-automation",
		"ops-regression.json",
		"certutil",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/acceptance/p52-ops-iter.md is missing %q", want)
		}
	}
}
