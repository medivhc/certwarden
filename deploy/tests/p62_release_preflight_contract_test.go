package tests

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type releasePreflightReport struct {
	Product   string `json:"product"`
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	OK        bool   `json:"ok"`
	Failures  int    `json:"failures"`
	Warnings  int    `json:"warnings"`
	ReportDir string `json:"report_dir"`
	Steps     []struct {
		Name       string `json:"name"`
		Status     string `json:"status"`
		DurationMS int    `json:"duration_ms"`
		Detail     string `json:"detail"`
		Log        string `json:"log"`
	} `json:"steps"`
}

// TestP62ReleasePreflightContract pins the release preflight drill, its
// Makefile/docs wiring, and the release index gaps closed in p62.
func TestP62ReleasePreflightContract(t *testing.T) {
	const scriptPath = "deploy/tests/release-preflight.sh"
	assertExecutable(t, scriptPath)
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"VERSION",
		"CHANGELOG.md",
		"RELEASE-CHECKLIST.md",
		"docs/acceptance",
		"pre-release-check.sh",
		"--skip-tests --allow-dirty --json",
		"alert-threshold-drill",
		"docs-consistency",
		"release-preflight.json",
		"release-preflight.md",
		"--report-dir",
		"--skip-gates",
		"--json",
		"exit 2",
		"acceptance-index",
		"pre-release-metadata",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("%s is missing %q", scriptPath, want)
		}
	}

	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"release-preflight:",
		"deploy/tests/release-preflight.sh",
		"RELEASE_PREFLIGHT_REPORT_DIR",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}
	for _, file := range []string{
		"README.md",
		"docs/RELEASE.md",
		"RELEASE-CHECKLIST.md",
		"deploy/README.md",
	} {
		if !strings.Contains(readFile(t, file), "release-preflight") {
			t.Errorf("%s does not document release-preflight", file)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make alert-threshold-drill",
		"make release-preflight",
		"docs/acceptance/p60-admin-cli.md",
		"docs/acceptance/p60-par-release-index.md",
		"docs/acceptance/p61-par-ops.md",
		"docs/acceptance/p62-par-ops.md",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p62-par-ops",
		"docs/acceptance/p62-par-ops.md",
		"make release-preflight",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p62-par-ops.md")
	for _, want := range []string{
		"# P62 验收：发布预检演练与基准刷新",
		"p62-par-ops",
		"2ce96c0",
		"make release-preflight",
		"TestP62ReleasePreflightContract",
		"docs/benchmarks.md",
		"make alert-threshold-drill",
		"make docs-consistency",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("docs/acceptance/p62-par-ops.md is missing %q", want)
		}
	}
}

// TestP62ReleasePreflightRuns executes the fast metadata path of the drill in a
// temp report directory and validates its JSON/Markdown report semantics.
func TestP62ReleasePreflightRuns(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	dir := t.TempDir()
	cmd := exec.Command("bash", "release-preflight.sh", "--skip-gates", "--report-dir", dir, "--json")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("release-preflight.sh --skip-gates: %v\n%s\n%s", err, out, stderr.String())
	}
	var report releasePreflightReport
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("decode release-preflight JSON: %v\n%s", err, out)
	}
	if report.Product != "certwarden" || report.Kind != "release-preflight" || !report.OK || report.Failures != 0 {
		t.Fatalf("unexpected preflight report: %+v", report)
	}
	if report.ReportDir != dir {
		t.Errorf("report_dir = %q, want %q", report.ReportDir, dir)
	}
	if len(report.Steps) != 6 {
		t.Fatalf("steps = %d, want 6", len(report.Steps))
	}
	wantSteps := []struct {
		name   string
		status string
	}{
		{"metadata", "pass"},
		{"acceptance-index", "pass"},
		{"release-assets", "pass"},
		{"pre-release-metadata", "pass"},
		{"alert-threshold-drill", "skip"},
		{"docs-consistency", "skip"},
	}
	for i, want := range wantSteps {
		got := report.Steps[i]
		if got.Name != want.name || got.Status != want.status {
			t.Errorf("step[%d] = %s/%s, want %s/%s", i, got.Name, got.Status, want.name, want.status)
		}
		if got.Status == "pass" && got.Log == "" {
			t.Errorf("step %s has no log path", got.Name)
		}
	}
	jsonPath := filepath.Join(dir, "release-preflight.json")
	mdPath := filepath.Join(dir, "release-preflight.md")
	if _, err := os.Stat(jsonPath); err != nil {
		t.Errorf("missing JSON report: %v", err)
	}
	md, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read markdown report: %v", err)
	}
	for _, want := range []string{
		"# certwarden release preflight",
		"| metadata | pass |",
		"| acceptance-index | pass |",
		"| release-assets | pass |",
		"| pre-release-metadata | pass |",
	} {
		if !strings.Contains(string(md), want) {
			t.Errorf("release-preflight.md is missing %q", want)
		}
	}

	unknown := exec.Command("bash", "release-preflight.sh", "--not-a-flag")
	out, err = unknown.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("unknown flag error = %v, want exit 2\n%s", err, out)
	}
}
