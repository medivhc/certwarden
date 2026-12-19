package tests

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type auditDrillReport struct {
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

// TestP66AuditDrillContract pins the runnable audit export/prune drill, its
// Makefile/docs wiring, release checklist gate, and p66 acceptance index.
func TestP66AuditDrillContract(t *testing.T) {
	const scriptPath = "deploy/tests/audit-drill.sh"
	assertExecutable(t, scriptPath)
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"INSERT INTO audit_log",
		"audit --data-dir \"$data\" --since all --json",
		"audit --data-dir \"$data\" --limit 0",
		"audit export --data-dir \"$data\" --out \"$archive/all.jsonl\" --json",
		"audit export --data-dir \"$data\" --out \"$archive/alice.jsonl\" --action order.create --json",
		"audit prune --data-dir \"$data\" --older-than \"$cutoff\" --json",
		"audit prune --data-dir \"$data\" --older-than \"$cutoff\" --apply --json",
		"is not a finite retention window",
		"--older-than is required",
		"sha256",
		"dry_run",
		"audit-drill.json",
		"audit-drill.md",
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
		"audit-drill:",
		"deploy/tests/audit-drill.sh",
		"AUDIT_DRILL_REPORT_DIR",
		"AUDIT_DRILL_FLAGS",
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
	if !strings.Contains(phony, "audit-drill") {
		t.Errorf("Makefile .PHONY is missing audit-drill")
	}
	for _, file := range []string{
		"README.md",
		"docs/RELEASE.md",
		"RELEASE-CHECKLIST.md",
		"deploy/README.md",
		"docs/CLI.md",
		"docs/DEPLOY.md",
		"docs/RUNBOOK.md",
	} {
		if !strings.Contains(readFile(t, file), "audit-drill") {
			t.Errorf("%s does not document audit-drill", file)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make audit-drill",
		"docs/acceptance/p66-par-ops.md",
		"audit export --out",
		"audit prune",
		"sha256",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p66-par-ops",
		"docs/acceptance/p66-par-ops.md",
		"make audit-drill",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p66-par-ops.md")
	for _, want := range []string{
		"# P66 验收：审计归档/保留 CLI 演练与基准刷新",
		"p66-par-ops",
		"daadceb",
		"make audit-drill",
		"TestP66AuditDrillContract",
		"TestP66AuditDrillRuns",
		"docs/benchmarks.md",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("docs/acceptance/p66-par-ops.md is missing %q", want)
		}
	}
}

// TestP66AuditDrillRuns executes the audit CLI drill and validates its
// JSON/Markdown report and unknown-flag exit code.
func TestP66AuditDrillRuns(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	cmd := exec.Command("bash", "audit-drill.sh", "--report-dir", dir, "--json")
	cmd.Env = append(os.Environ(), "GO="+goCommand(t))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("audit-drill.sh: %v\n%s\n%s", err, out, stderr.String())
	}
	var report auditDrillReport
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("decode audit-drill JSON: %v\n%s", err, out)
	}
	if report.Product != "certwarden" || report.Kind != "audit-drill" || !report.OK || report.Failures != 0 {
		t.Fatalf("unexpected audit drill report: %+v", report)
	}
	if report.ReportDir != dir {
		t.Errorf("report_dir = %q, want %q", report.ReportDir, dir)
	}
	wantSteps := []string{
		"build-binary",
		"seed-audit",
		"query-filters",
		"query-bounds",
		"export-archive",
		"prune-dryrun",
		"prune-apply",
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
	if _, err := os.Stat(filepath.Join(dir, "audit-drill.json")); err != nil {
		t.Errorf("missing JSON report: %v", err)
	}
	md, err := os.ReadFile(filepath.Join(dir, "audit-drill.md"))
	if err != nil {
		t.Fatalf("read markdown report: %v", err)
	}
	for _, want := range []string{
		"# certwarden audit drill",
		"| build-binary | pass |",
		"| seed-audit | pass |",
		"| query-filters | pass |",
		"| query-bounds | pass |",
		"| export-archive | pass |",
		"| prune-dryrun | pass |",
		"| prune-apply | pass |",
		"| guardrails | pass |",
		"| final-state | pass |",
	} {
		if !strings.Contains(string(md), want) {
			t.Errorf("audit-drill.md is missing %q", want)
		}
	}

	unknown := exec.Command("bash", "audit-drill.sh", "--not-a-flag")
	out, err = unknown.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("unknown flag error = %v, want exit 2\n%s", err, out)
	}
}
