package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestVersionFrozenAt10Candidate(t *testing.T) {
	version := canonicalVersion(t)
	if !regexp.MustCompile(`^v1\.0\.0(-rc\.[0-9]+)?$`).MatchString(version) {
		t.Fatalf("VERSION %q is not a 1.0 candidate (want v1.0.0-rc.N or v1.0.0)", version)
	}
	if !strings.Contains(readFile(t, "CHANGELOG.md"), "## ["+version+"]") {
		t.Fatalf("CHANGELOG.md has no release section for %s", version)
	}
}

func TestE2EAcceptanceScriptAndWiring(t *testing.T) {
	script := requireExecutable(t, "deploy/e2e-acceptance.sh")
	for _, want := range []string{
		"install.sh", "drill", "backup", "restore-drill", "verify",
		"e2e-report.json", "e2e-report.md", "issue-renew", "recovery-drill",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("e2e-acceptance.sh is missing %q", want)
		}
	}
	if !strings.Contains(readFile(t, "Makefile"), "e2e-acceptance:") {
		t.Error("Makefile is missing the e2e-acceptance target")
	}
	if !strings.Contains(readFile(t, ".github/workflows/ci.yml"), "make e2e-acceptance") {
		t.Error("CI does not run make e2e-acceptance")
	}
}

func TestPrometheusVerifyScriptAndWiring(t *testing.T) {
	script := requireExecutable(t, "deploy/tests/prometheus-verify.sh")
	for _, want := range []string{
		"go", "deploy/prometheus", "internal/telemetry", "promtool", "check rules",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("prometheus-verify.sh is missing %q", want)
		}
	}
	makefile := readFile(t, "Makefile")
	for _, want := range []string{"prometheus-verify:", "prometheus-check: prometheus-verify"} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}
	if !strings.Contains(readFile(t, ".github/workflows/ci.yml"), "make prometheus-verify") {
		t.Error("CI does not run make prometheus-verify")
	}
}

func TestCleanInstallSmokeScriptAndWiring(t *testing.T) {
	script := requireExecutable(t, "deploy/tests/clean-install-smoke.sh")
	for _, want := range []string{
		"env -i", "release.sh", "install.sh", "doctor", "sha256sum", "VERSION",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("clean-install-smoke.sh is missing %q", want)
		}
	}
	if !strings.Contains(readFile(t, "Makefile"), "clean-install-smoke:") {
		t.Error("Makefile is missing the clean-install-smoke target")
	}
	if !strings.Contains(readFile(t, ".github/workflows/ci.yml"), "make clean-install-smoke") {
		t.Error("CI does not run make clean-install-smoke")
	}
}

func TestP10DocsAndChecklistDescribeNewGates(t *testing.T) {
	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make e2e-acceptance",
		"make prometheus-verify",
		"make clean-install-smoke",
		"1.0",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	doc := readFile(t, "docs/E2E-ACCEPTANCE.md")
	for _, want := range []string{
		"e2e-acceptance", "install", "issue", "renew", "backup", "restore-drill",
		"verify", "e2e-report.json", "e2e-report.md",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/E2E-ACCEPTANCE.md is missing %q", want)
		}
	}

	for _, file := range []string{"README.md", "docs/RELEASE.md", "deploy/README.md"} {
		if !strings.Contains(readFile(t, file), "e2e-acceptance") {
			t.Errorf("%s does not mention e2e-acceptance", file)
		}
	}
}

func requireExecutable(t *testing.T, name string) string {
	t.Helper()
	assertExecutable(t, name)
	return readFile(t, name)
}

// assertExecutable verifies the POSIX executable bit where it is meaningful.
// Windows checkouts do not preserve Unix modes, so the content checks still
// run there but the mode assertion is skipped.
func assertExecutable(t *testing.T, name string) {
	t.Helper()
	info, err := os.Stat(filepath.Join(repoRoot, name))
	if err != nil {
		t.Fatalf("stat %s: %v", name, err)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		t.Fatalf("%s is not executable", name)
	}
}
