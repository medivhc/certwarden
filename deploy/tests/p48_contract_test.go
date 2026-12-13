package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP48FailureReportingAndRotationJourney keeps the p48 failure-reporting
// chain and certificate rotation journey wired to their operator entry points.
// It intentionally checks files instead of re-running the shell drill so
// `make docs-consistency` stays fast; the actual end-to-end rehearsal is
// `make backup-corruption-drill-failure`.
func TestP48FailureReportingAndRotationJourney(t *testing.T) {
	const wrapperPath = "deploy/scripts/certwarden-backup-corruption-drill.sh"
	wrapper := readFile(t, wrapperPath)
	for _, want := range []string{
		"FAILURE_WEBHOOK_URL",
		"FAILURE_WEBHOOK_TIMEOUT",
		"FAILURE_HOOK",
		"notify_failure",
		`"schema":"certwarden.alert/v1"`,
		`"type":"drill.failed"`,
		`"severity":"critical"`,
		`"exit_code":%s`,
		`"report":"%s"`,
		`"artifacts":"%s"`,
		"curl -fsS",
		"DRILL_FAILURE_REASON",
		"DRILL_FAILURE_ARTIFACTS",
	} {
		if !strings.Contains(wrapper, want) {
			t.Errorf("%s is missing %q", wrapperPath, want)
		}
	}

	const rehearsalPath = "deploy/tests/backup-corruption-cron-failure.sh"
	rehearsal := readFile(t, rehearsalPath)
	for _, want := range []string{
		"FAILURE_WEBHOOK_URL",
		"FAILURE_HOOK",
		`"type": *"drill.failed"`,
		"failing-drill",
		"drill.err",
		"success path",
		"no failure notification",
		"--keep",
		"--json",
	} {
		if !strings.Contains(rehearsal, want) {
			t.Errorf("%s is missing %q", rehearsalPath, want)
		}
	}
	info, err := os.Stat(filepath.Join(repoRoot, rehearsalPath))
	if err != nil {
		t.Fatalf("stat %s: %v", rehearsalPath, err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("%s is not executable", rehearsalPath)
	}

	env := readFile(t, "deploy/examples/backup-corruption.env.example")
	for _, want := range []string{
		"FAILURE_WEBHOOK_URL=",
		"FAILURE_WEBHOOK_TIMEOUT=10",
		"FAILURE_HOOK=",
	} {
		if !strings.Contains(env, want) {
			t.Errorf("backup-corruption.env.example is missing %q", want)
		}
	}
	cron := readFile(t, "deploy/examples/cron.d/certwarden-backup-corruption")
	for _, want := range []string{
		"FAILURE_WEBHOOK_URL",
		"FAILURE_HOOK",
		"drill.failed",
	} {
		if !strings.Contains(cron, want) {
			t.Errorf("cron example is missing %q", want)
		}
	}
	installer := readFile(t, "deploy/install.sh")
	for _, want := range []string{
		"FAILURE_WEBHOOK_URL=",
		"FAILURE_WEBHOOK_TIMEOUT=10",
		"FAILURE_HOOK=",
	} {
		if !strings.Contains(installer, want) {
			t.Errorf("deploy/install.sh is missing %q", want)
		}
	}

	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"backup-corruption-drill-failure:",
		"deploy/tests/backup-corruption-cron-failure.sh",
		"rotation-journey:",
		"TestCertificateRotationJourney",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	journey := readFile(t, "internal/integration/rotation_journey_test.go")
	for _, want := range []string{
		"func TestCertificateRotationJourney",
		"SetClock",
		`scheduler.ProcessDue`,
		`types[1] != "renewed"`,
		`CurrentVersion != 2`,
		`BundleETag`,
		`os.Stat(filepath.Join(outputDir, certID, version, "fullchain.pem"))`,
	} {
		if !strings.Contains(journey, want) {
			t.Errorf("rotation_journey_test.go is missing %q", want)
		}
	}

	runbook := readFile(t, "docs/runbook-backup-corruption.md")
	for _, want := range []string{
		"## 3.4 失败上报链路（端到端演练）",
		"FAILURE_WEBHOOK_URL",
		"FAILURE_HOOK",
		"drill.failed",
		"make backup-corruption-drill-failure",
		"backup-corruption-cron-failure.sh",
		"MAILTO",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/runbook-backup-corruption.md is missing %q", want)
		}
	}
	runbookMain := readFile(t, "docs/RUNBOOK.md")
	for _, want := range []string{
		"**失败上报（cron/定时）**",
		"drill.failed",
		"make backup-corruption-drill-failure",
	} {
		if !strings.Contains(runbookMain, want) {
			t.Errorf("docs/RUNBOOK.md is missing %q", want)
		}
	}
	drill := readFile(t, "docs/drill.md")
	for _, want := range []string{
		"FAILURE_WEBHOOK_URL",
		"FAILURE_HOOK",
		"backup-corruption-drill-failure",
		"runbook-backup-corruption.md#34-失败上报链路端到端演练",
	} {
		if !strings.Contains(drill, want) {
			t.Errorf("docs/drill.md is missing %q", want)
		}
	}

	notes := readFile(t, "docs/RELEASE-NOTES-GA.md")
	for _, want := range []string{
		"p48",
		"acceptance/p48-mainline-deepening.md",
		"make backup-corruption-drill-failure",
		"make rotation-journey",
		"TestCertificateRotationJourney",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("docs/RELEASE-NOTES-GA.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	unreleased := sectionBefore(changelog, "## [v1.0.0]", t)
	for _, want := range []string{
		"p48",
		"FAILURE_WEBHOOK_URL",
		"drill.failed",
		"TestCertificateRotationJourney",
		"docs/acceptance/p48-mainline-deepening.md",
	} {
		if !strings.Contains(unreleased, want) {
			t.Errorf("CHANGELOG Unreleased is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make backup-corruption-drill-failure",
		"make rotation-journey",
		"docs/acceptance/p48-mainline-deepening.md",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	report := readFile(t, "docs/acceptance/p48-mainline-deepening.md")
	for _, want := range []string{
		"# P48 主线深化：演练失败上报与证书轮换旅程",
		"main-dev",
		"FAILURE_WEBHOOK_URL",
		"FAILURE_HOOK",
		"drill.failed",
		"make backup-corruption-drill-failure",
		"TestCertificateRotationJourney",
		"make rotation-journey",
		"遗留风险",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("p48 acceptance report is missing %q", want)
		}
	}
}
