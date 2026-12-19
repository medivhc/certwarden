package tests

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type rollbackDrillReport struct {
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

// TestP63RollbackDrillContract pins the runnable upgrade/rollback drill, its
// Makefile/docs wiring, release checklist gate, and p63 acceptance index.
func TestP63RollbackDrillContract(t *testing.T) {
	const scriptPath = "deploy/tests/rollback-drill.sh"
	assertExecutable(t, scriptPath)
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"CERTWARDEN_ROOT",
		"upgrade --binary",
		"rollback --to v2",
		"pre-upgrade-*.tar.gz",
		"tar -tzf",
		"broken-server",
		"failed-upgrade-auto-rollback",
		"master-key.sha256",
		"rollback-drill.json",
		"rollback-drill.md",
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
		"rollback-drill:",
		"deploy/tests/rollback-drill.sh",
		"ROLLBACK_DRILL_REPORT_DIR",
		"ROLLBACK_DRILL_FLAGS",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}
	if !strings.Contains(makefile, "rollback-drill") {
		t.Errorf("Makefile .PHONY is missing rollback-drill")
	}
	for _, file := range []string{
		"README.md",
		"docs/RELEASE.md",
		"RELEASE-CHECKLIST.md",
		"deploy/README.md",
	} {
		if !strings.Contains(readFile(t, file), "rollback-drill") {
			t.Errorf("%s does not document rollback-drill", file)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make rollback-drill",
		"docs/acceptance/p63-par-ops.md",
		"failed upgrade auto-rollback",
		"rollback --to v2",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p63-par-ops",
		"docs/acceptance/p63-par-ops.md",
		"make rollback-drill",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p63-par-ops.md")
	for _, want := range []string{
		"# P63 验收：升级回滚演练与基准刷新",
		"p63-par-ops",
		"5c91cfb",
		"make rollback-drill",
		"TestP63RollbackDrillContract",
		"TestP63RollbackDrillRuns",
		"docs/benchmarks.md",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("docs/acceptance/p63-par-ops.md is missing %q", want)
		}
	}
}

// TestP63RollbackDrillRuns executes the staged upgrade/rollback drill and
// validates its JSON/Markdown report and unknown-flag exit code.
func TestP63RollbackDrillRuns(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	dir := t.TempDir()
	cmd := exec.Command("bash", "rollback-drill.sh", "--report-dir", dir, "--json")
	cmd.Env = append(os.Environ(), "GO="+goCommand(t))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("rollback-drill.sh: %v\n%s\n%s", err, out, stderr.String())
	}
	var report rollbackDrillReport
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("decode rollback-drill JSON: %v\n%s", err, out)
	}
	if report.Product != "certwarden" || report.Kind != "rollback-drill" || !report.OK || report.Failures != 0 {
		t.Fatalf("unexpected rollback drill report: %+v", report)
	}
	if report.ReportDir != dir {
		t.Errorf("report_dir = %q, want %q", report.ReportDir, dir)
	}
	wantSteps := []string{
		"build-binaries",
		"install-v1",
		"upgrade-v2",
		"rollback-v1",
		"failed-upgrade-auto-rollback",
		"rollback-to-v2",
		"post-checks",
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
	if _, err := os.Stat(filepath.Join(dir, "rollback-drill.json")); err != nil {
		t.Errorf("missing JSON report: %v", err)
	}
	md, err := os.ReadFile(filepath.Join(dir, "rollback-drill.md"))
	if err != nil {
		t.Fatalf("read markdown report: %v", err)
	}
	for _, want := range []string{
		"# certwarden rollback drill",
		"| build-binaries | pass |",
		"| install-v1 | pass |",
		"| upgrade-v2 | pass |",
		"| rollback-v1 | pass |",
		"| failed-upgrade-auto-rollback | pass |",
		"| rollback-to-v2 | pass |",
		"| post-checks | pass |",
	} {
		if !strings.Contains(string(md), want) {
			t.Errorf("rollback-drill.md is missing %q", want)
		}
	}

	unknown := exec.Command("bash", "rollback-drill.sh", "--not-a-flag")
	out, err = unknown.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("unknown flag error = %v, want exit 2\n%s", err, out)
	}
}

func goCommand(t *testing.T) string {
	t.Helper()
	if goBin := os.Getenv("GO"); goBin != "" {
		return goBin
	}
	path, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go toolchain not found: %v", err)
	}
	return path
}
