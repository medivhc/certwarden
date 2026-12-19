package tests

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type alertEscalationDrillReport struct {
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

// TestP64AlertEscalationDrillContract pins the runnable on-call CLI drill, its
// Makefile/docs wiring, release checklist gate, and p64 acceptance index.
func TestP64AlertEscalationDrillContract(t *testing.T) {
	const scriptPath = "deploy/tests/alert-escalation-drill.sh"
	assertExecutable(t, scriptPath)
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"migrate --data-dir",
		"INSERT INTO alert_state",
		"alerts ack",
		"silence --certificate cert_ops64",
		"unsilence --id",
		"resolve-by-key",
		`certificate.expiring\x00cert_ops64\x00expiring-7d`,
		"refusing to acknowledge every alert",
		"refusing to silence every alert",
		"alert not found",
		"raw NUL byte",
		"alert-escalation-drill.json",
		"alert-escalation-drill.md",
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
		"alert-escalation-drill:",
		"deploy/tests/alert-escalation-drill.sh",
		"ALERT_ESCALATION_REPORT_DIR",
		"ALERT_ESCALATION_FLAGS",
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
	if !strings.Contains(phony, "alert-escalation-drill") {
		t.Errorf("Makefile .PHONY is missing alert-escalation-drill")
	}
	for _, file := range []string{
		"README.md",
		"docs/RELEASE.md",
		"RELEASE-CHECKLIST.md",
		"deploy/README.md",
		"docs/RUNBOOK.md",
		"docs/runbook-alert-escalation.md",
	} {
		if !strings.Contains(readFile(t, file), "alert-escalation-drill") {
			t.Errorf("%s does not document alert-escalation-drill", file)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make alert-escalation-drill",
		"docs/acceptance/p64-par-ops.md",
		"alerts ack",
		"escaped key",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p64-par-ops",
		"docs/acceptance/p64-par-ops.md",
		"make alert-escalation-drill",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p64-par-ops.md")
	for _, want := range []string{
		"# P64 验收：告警升级 CLI 演练与基准刷新",
		"p64-par-ops",
		"87d9592",
		"make alert-escalation-drill",
		"TestP64AlertEscalationDrillContract",
		"TestP64AlertEscalationDrillRuns",
		"docs/benchmarks.md",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("docs/acceptance/p64-par-ops.md is missing %q", want)
		}
	}
}

// TestP64AlertEscalationDrillRuns executes the CLI escalation drill and
// validates its JSON/Markdown report and unknown-flag exit code.
func TestP64AlertEscalationDrillRuns(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	cmd := exec.Command("bash", "alert-escalation-drill.sh", "--report-dir", dir, "--json")
	cmd.Env = append(os.Environ(), "GO="+goCommand(t))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("alert-escalation-drill.sh: %v\n%s\n%s", err, out, stderr.String())
	}
	var report alertEscalationDrillReport
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("decode alert-escalation-drill JSON: %v\n%s", err, out)
	}
	if report.Product != "certwarden" || report.Kind != "alert-escalation-drill" || !report.OK || report.Failures != 0 {
		t.Fatalf("unexpected alert escalation drill report: %+v", report)
	}
	if report.ReportDir != dir {
		t.Errorf("report_dir = %q, want %q", report.ReportDir, dir)
	}
	wantSteps := []string{
		"build-binary",
		"seed-alerts",
		"list-firing",
		"ack-alert",
		"silence-window",
		"resolve-by-key",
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
	if _, err := os.Stat(filepath.Join(dir, "alert-escalation-drill.json")); err != nil {
		t.Errorf("missing JSON report: %v", err)
	}
	md, err := os.ReadFile(filepath.Join(dir, "alert-escalation-drill.md"))
	if err != nil {
		t.Fatalf("read markdown report: %v", err)
	}
	for _, want := range []string{
		"# certwarden alert escalation drill",
		"| build-binary | pass |",
		"| seed-alerts | pass |",
		"| list-firing | pass |",
		"| ack-alert | pass |",
		"| silence-window | pass |",
		"| resolve-by-key | pass |",
		"| guardrails | pass |",
		"| final-state | pass |",
	} {
		if !strings.Contains(string(md), want) {
			t.Errorf("alert-escalation-drill.md is missing %q", want)
		}
	}

	unknown := exec.Command("bash", "alert-escalation-drill.sh", "--not-a-flag")
	out, err = unknown.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("unknown flag error = %v, want exit 2\n%s", err, out)
	}
}
