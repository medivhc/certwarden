package tests

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type dashboardDrillReport struct {
	Product   string `json:"product"`
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	OK        bool   `json:"ok"`
	Failures  int    `json:"failures"`
	ReportDir string `json:"report_dir"`
	Steps     []struct {
		Name       string `json:"name"`
		Status     string `json:"status"`
		DurationMS int    `json:"duration_ms"`
		Detail     string `json:"detail"`
		Log        string `json:"log"`
	} `json:"steps"`
}

// TestP65DashboardDrillContract pins the runnable dashboard publish drill, its
// Makefile/docs wiring, release checklist gate, and p65 acceptance index.
func TestP65DashboardDrillContract(t *testing.T) {
	const scriptPath = "deploy/tests/dashboard-drill.sh"
	assertExecutable(t, scriptPath)
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"migrate --data-dir",
		"INSERT INTO certificates",
		"INSERT INTO agent_cert_reports",
		"dashboard --data-dir \"$data\" --json",
		"dashboard --data-dir \"$data\" --out \"$out\"",
		"--warning 336h --critical 72h",
		"nothing to do",
		"must not exceed",
		"not readable",
		"status.json",
		"dashboard-drill.json",
		"dashboard-drill.md",
		"--report-dir",
		"--json",
		"exit 2",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("%s is missing %q", scriptPath, want)
		}
	}

	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"dashboard-drill:",
		"deploy/tests/dashboard-drill.sh",
		"DASHBOARD_DRILL_REPORT_DIR",
		"DASHBOARD_DRILL_FLAGS",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}
	phony := ""
	for _, line := range strings.Split(makefile, "\n") {
		if strings.HasPrefix(line, ".PHONY:") {
			phony = line
			break
		}
	}
	if !strings.Contains(phony, "dashboard-drill") {
		t.Errorf("Makefile .PHONY is missing dashboard-drill")
	}
	for _, file := range []string{
		"README.md",
		"docs/RELEASE.md",
		"RELEASE-CHECKLIST.md",
		"deploy/README.md",
		"docs/DASHBOARD.md",
		"docs/RUNBOOK.md",
	} {
		if !strings.Contains(readFile(t, file), "dashboard-drill") {
			t.Errorf("%s does not document dashboard-drill", file)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make dashboard-drill",
		"docs/acceptance/p65-par-ops.md",
		"status.json",
		"dashboard --out",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p65-par-ops",
		"docs/acceptance/p65-par-ops.md",
		"make dashboard-drill",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p65-par-ops.md")
	for _, want := range []string{
		"# P65 验收：看板发布 CLI 演练与基准刷新",
		"p65-par-ops",
		"ede1552",
		"make dashboard-drill",
		"TestP65DashboardDrillContract",
		"TestP65DashboardDrillRuns",
		"docs/benchmarks.md",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("docs/acceptance/p65-par-ops.md is missing %q", want)
		}
	}
}

// TestP65DashboardDrillRuns executes the dashboard CLI drill and validates its
// JSON/Markdown report and unknown-flag exit code.
func TestP65DashboardDrillRuns(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	cmd := exec.Command("bash", "dashboard-drill.sh", "--report-dir", dir, "--json")
	cmd.Env = append(os.Environ(), "GO="+goCommand(t))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("dashboard-drill.sh: %v\n%s\n%s", err, out, stderr.String())
	}
	var report dashboardDrillReport
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("decode dashboard-drill JSON: %v\n%s", err, out)
	}
	if report.Product != "certwarden" || report.Kind != "dashboard-drill" || !report.OK || report.Failures != 0 {
		t.Fatalf("unexpected dashboard drill report: %+v", report)
	}
	if report.ReportDir != dir {
		t.Errorf("report_dir = %q, want %q", report.ReportDir, dir)
	}
	wantSteps := []string{
		"build-binary",
		"seed-dashboard",
		"snapshot-json",
		"publish-directory",
		"custom-thresholds",
		"guardrails",
		"final-state",
	}
	if len(report.Steps) != len(wantSteps) {
		t.Fatalf("steps = %d, want %d", len(report.Steps), len(wantSteps))
	}
	for i, name := range wantSteps {
		got := report.Steps[i]
		if got.Name != name || got.Status != "pass" {
			t.Errorf("step[%d] = %s/%s, want %s/pass", i, got.Name, got.Status, name)
		}
		if got.Log == "" {
			t.Errorf("step %s has no log path", got.Name)
		}
		if _, err := os.Stat(got.Log); err != nil {
			t.Errorf("step %s log missing: %v", got.Name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "dashboard-drill.json")); err != nil {
		t.Errorf("missing JSON report: %v", err)
	}
	md, err := os.ReadFile(filepath.Join(dir, "dashboard-drill.md"))
	if err != nil {
		t.Fatalf("read markdown report: %v", err)
	}
	for _, want := range []string{
		"# certwarden dashboard drill",
		"| build-binary | pass |",
		"| seed-dashboard | pass |",
		"| snapshot-json | pass |",
		"| publish-directory | pass |",
		"| custom-thresholds | pass |",
		"| guardrails | pass |",
		"| final-state | pass |",
	} {
		if !strings.Contains(string(md), want) {
			t.Errorf("dashboard-drill.md is missing %q", want)
		}
	}

	unknown := exec.Command("bash", "dashboard-drill.sh", "--not-a-flag")
	out, err = unknown.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("unknown flag error = %v, want exit 2\n%s", err, out)
	}
}
