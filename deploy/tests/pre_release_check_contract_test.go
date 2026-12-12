package tests

import (
	"os/exec"
	"strings"
	"testing"
)

// TestPreReleaseCheckScriptAndWiring keeps the local release gate, its
// Makefile target, and the release docs from drifting apart. The script itself
// performs the expensive checks; this contract test only validates the static
// wiring and shell syntax.
func TestPreReleaseCheckScriptAndWiring(t *testing.T) {
	assertExecutable(t, "deploy/pre-release-check.sh")

	script := readFile(t, "deploy/pre-release-check.sh")
	for _, want := range []string{
		"VERSION",
		"CHANGELOG.md",
		"RELEASE-CHECKLIST.md",
		"deploy/install.sh",
		"deploy/release.sh",
		"deploy/examples/server.yaml",
		"deploy/examples/agent.yaml",
		"bash -n",
		"make -C \"$repo\"",
		"fmt-check",
		"vet",
		"test",
		"--allow-dirty",
		"--skip-tests",
		"--json",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy/pre-release-check.sh is missing %q", want)
		}
	}

	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"pre-release-check:",
		"deploy/pre-release-check.sh",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	ci := readFile(t, ".github/workflows/ci.yml")
	if !strings.Contains(ci, "make pre-release-check") {
		t.Error("CI does not run `make pre-release-check`")
	}
}

func TestPreReleaseCheckIsDocumented(t *testing.T) {
	for _, file := range []string{
		"README.md",
		"docs/RELEASE.md",
		"RELEASE-CHECKLIST.md",
		"docs/RUNBOOK.md",
		"deploy/README.md",
	} {
		if !strings.Contains(readFile(t, file), "pre-release-check") {
			t.Errorf("%s does not mention pre-release-check", file)
		}
	}

	release := readFile(t, "docs/RELEASE.md")
	for _, want := range []string{
		"## 5. 升级",
		"### 5.1 升级前检查",
		"### 5.4 升级 agent 舰队",
		"### 6.1 二进制回滚",
		"### 6.2 数据恢复回滚",
		"### 6.3 agent 回滚",
		"renewal.concurrency",
		"canary",
	} {
		if !strings.Contains(release, want) {
			t.Errorf("docs/RELEASE.md is missing %q", want)
		}
	}
}

func TestPreReleaseCheckShellSyntax(t *testing.T) {
	cmd := exec.Command("bash", "-n", "../pre-release-check.sh")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash -n deploy/pre-release-check.sh: %v\n%s", err, out)
	}
}
