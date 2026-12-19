package tests

import (
	"strings"
	"testing"
)

// TestCrossPlatformDocsAndCIWiring keeps the W-40 deliverables from drifting:
// PLATFORMS.md, the CI matrix, the local cross-check target, and release
// packaging must all keep Windows and Android in scope.
func TestCrossPlatformDocsAndCIWiring(t *testing.T) {
	platforms := readFile(t, "docs/PLATFORMS.md")
	for _, want := range []string{
		"Windows", "Android", "Termux",
		"GOOS=windows", "GOOS=android",
		"service install", "hooks_disabled", "no-hooks",
		"退避", "fallback_url", "ETag", "GET/HEAD", "只发往主端点",
		"C:\\ProgramData\\certwarden",
	} {
		if !strings.Contains(platforms, want) {
			t.Errorf("docs/PLATFORMS.md is missing %q", want)
		}
	}
	if !strings.Contains(readFile(t, "README.md"), "docs/PLATFORMS.md") {
		t.Error("README.md does not link to docs/PLATFORMS.md")
	}

	ci := readFile(t, ".github/workflows/ci.yml")
	for _, want := range []string{
		"windows-latest", "android/arm64", "GOOS: android",
		"Compile tests for android/arm64", "go test -count=1 $pkg",
	} {
		if !strings.Contains(ci, want) {
			t.Errorf(".github/workflows/ci.yml is missing %q", want)
		}
	}

	makefile := readFile(t, "Makefile")
	for _, want := range []string{"cross-check:", "release-platforms:", "windows/amd64", "android/arm64"} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	script := readFile(t, "deploy/release.sh")
	for _, want := range []string{"windows | android", "warden-agent.exe", "agent-only"} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy/release.sh is missing %q", want)
		}
	}
}
