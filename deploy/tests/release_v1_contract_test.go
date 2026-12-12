package tests

import (
	"strings"
	"testing"
)

func TestVersionIsV100(t *testing.T) {
	if version := canonicalVersion(t); version != "v1.0.0" {
		t.Fatalf("VERSION = %q, want v1.0.0", version)
	}
}

func TestChangelogHasV100ReleaseNotes(t *testing.T) {
	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"## [v1.0.0]",
		"1.0 正式发布",
		"deploy/post-install-acceptance.sh",
		".github/workflows/release.yml",
		"已知限制",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}
}

func TestPostInstallAcceptanceScriptAndWiring(t *testing.T) {
	script := requireExecutable(t, "deploy/post-install-acceptance.sh")
	for _, want := range []string{
		"drill", "backup", "restore-drill", "verify",
		"post-install-report.json", "post-install-report.md",
		"--expected-version", "--install-root",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("post-install-acceptance.sh is missing %q", want)
		}
	}

	harness := requireExecutable(t, "deploy/tests/post-install-acceptance.sh")
	for _, want := range []string{
		"release.sh", "install.sh", "post-install-acceptance.sh", "SHA256SUMS",
	} {
		if !strings.Contains(harness, want) {
			t.Errorf("post-install acceptance harness is missing %q", want)
		}
	}

	if !strings.Contains(readFile(t, "Makefile"), "post-install-acceptance:") {
		t.Error("Makefile is missing the post-install-acceptance target")
	}
	if !strings.Contains(readFile(t, ".github/workflows/ci.yml"), "make post-install-acceptance") {
		t.Error("CI does not run make post-install-acceptance")
	}
}

func TestReleaseWorkflowBuildsTagAssets(t *testing.T) {
	workflow := readFile(t, ".github/workflows/release.yml")
	for _, want := range []string{
		"tags:",
		"v*",
		"Verify tag matches VERSION",
		"make release",
		"SHA256SUMS",
		"MANIFEST.json",
		"gh release create",
		"release-notes.md",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("release.yml is missing %q", want)
		}
	}
}

func TestDocsDescribeV100ReleaseProcess(t *testing.T) {
	release := readFile(t, "docs/RELEASE.md")
	for _, want := range []string{
		"v1.0.0",
		"git tag -a v1.0.0",
		"release notes",
		"make post-install-acceptance",
	} {
		if !strings.Contains(release, want) {
			t.Errorf("docs/RELEASE.md is missing %q", want)
		}
	}
	if !strings.Contains(readFile(t, "README.md"), "v1.0.0") {
		t.Error("README.md does not mention v1.0.0")
	}
	if !strings.Contains(readFile(t, "RELEASE-CHECKLIST.md"), "v1.0.0") {
		t.Error("RELEASE-CHECKLIST.md does not mention v1.0.0")
	}
}
