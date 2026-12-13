package tests

import (
	"os/exec"
	"strings"
	"testing"
)

// TestVerifyReleaseScriptAndWiring keeps the release-directory verifier, its
// Makefile target, CI/release workflows, and documentation from drifting apart.
func TestVerifyReleaseScriptAndWiring(t *testing.T) {
	assertExecutable(t, "deploy/verify-release.sh")

	script := readFile(t, "deploy/verify-release.sh")
	for _, want := range []string{
		"SHA256SUMS",
		"MANIFEST.json",
		"json_artifacts",
		"tar -tzf",
		"deploy/server.yaml",
		"deploy/secrets",
		"bin/warden-server",
		"bin/warden-agent",
		"--targets",
		"--require-source",
		"--allow-dirty",
		"--skip-binaries",
		"--json",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy/verify-release.sh is missing %q", want)
		}
	}

	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"release-verify:",
		"deploy/verify-release.sh",
		"RELEASE_VERIFY_FLAGS",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}
	if !strings.Contains(makefile, "release-verify") {
		t.Error("Makefile .PHONY is missing release-verify")
	}

	ci := readFile(t, ".github/workflows/ci.yml")
	if !strings.Contains(ci, "deploy/verify-release.sh") {
		t.Error("CI does not run deploy/verify-release.sh")
	}
	release := readFile(t, ".github/workflows/release.yml")
	for _, want := range []string{
		"deploy/verify-release.sh",
		"--require-source",
		"make pre-release-check",
	} {
		if !strings.Contains(release, want) {
			t.Errorf("release.yml is missing %q", want)
		}
	}
}

func TestVerifyReleaseIsDocumented(t *testing.T) {
	for _, file := range []string{
		"README.md",
		"docs/RELEASE.md",
		"RELEASE-CHECKLIST.md",
		"docs/RUNBOOK.md",
		"docs/DEPLOY.md",
		"deploy/README.md",
	} {
		if !strings.Contains(readFile(t, file), "release-verify") {
			t.Errorf("%s does not mention release-verify", file)
		}
	}

	release := readFile(t, "docs/RELEASE.md")
	for _, want := range []string{
		"deploy/verify-release.sh",
		"--targets",
		"--require-source",
		"--allow-dirty",
	} {
		if !strings.Contains(release, want) {
			t.Errorf("docs/RELEASE.md is missing %q", want)
		}
	}
}

func TestReleaseScriptHandlesLinkedWorktrees(t *testing.T) {
	script := readFile(t, "deploy/release.sh")
	if strings.Contains(script, `-d "$repo/.git"`) {
		t.Error("deploy/release.sh must not test $repo/.git as a directory; linked worktrees use a .git file")
	}
	if !strings.Contains(script, "git -C \"$repo\" rev-parse --git-dir") {
		t.Error("deploy/release.sh does not use git rev-parse for worktree-aware dirty detection")
	}
	// The verifier parses the exact one-line artifact objects emitted by
	// release.sh, so lock the producer/consumer pair together.
	if !strings.Contains(script, `{"name":`) {
		t.Error("deploy/release.sh no longer emits one-line MANIFEST artifact objects")
	}
	if !strings.Contains(readFile(t, "deploy/verify-release.sh"), `{"name":`) {
		t.Error("deploy/verify-release.sh no longer parses one-line MANIFEST artifact objects")
	}
}

func TestVerifyReleaseShellSyntax(t *testing.T) {
	cmd := exec.Command("bash", "-n", "../verify-release.sh")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash -n deploy/verify-release.sh: %v\n%s", err, out)
	}
}
