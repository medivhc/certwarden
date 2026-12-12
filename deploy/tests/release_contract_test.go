// Package tests contains repository-level release/acceptance contract tests.
//
// These tests run as part of `go test ./...` and keep the release metadata,
// packaging script, deployment checklist, and CI wiring from drifting apart.
// They are intentionally fast: runtime lifecycle checks live in
// deploy/tests/p8-acceptance.sh.
package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const repoRoot = "../.."

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

func canonicalVersion(t *testing.T) string {
	t.Helper()
	version := strings.TrimSpace(readFile(t, "VERSION"))
	if version == "" {
		t.Fatal("VERSION is empty")
	}
	semver := regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	if !semver.MatchString(version) {
		t.Fatalf("VERSION %q is not semver (want vMAJOR.MINOR.PATCH)", version)
	}
	return version
}

func TestVersionFileIsCanonical(t *testing.T) {
	version := canonicalVersion(t)
	if strings.ContainsAny(version, " \t/\\") {
		t.Fatalf("VERSION %q contains forbidden characters", version)
	}
}

func TestChangelogFirstReleaseMatchesVersion(t *testing.T) {
	version := canonicalVersion(t)
	changelog := readFile(t, "CHANGELOG.md")
	heading := regexp.MustCompile(`(?m)^## \[(v[0-9]+\.[0-9]+\.[0-9]+[^\]]*)\]`)
	match := heading.FindStringSubmatch(changelog)
	if match == nil {
		t.Fatal("CHANGELOG.md has no '## [vX.Y.Z]' release heading")
	}
	if match[1] != version {
		t.Fatalf("CHANGELOG first release is %q, VERSION is %q", match[1], version)
	}

	section := changelog[strings.Index(changelog, match[0])+len(match[0]):]
	if next := strings.Index(section, "\n## ["); next >= 0 {
		section = section[:next]
	}
	if strings.TrimSpace(section) == "" {
		t.Fatalf("CHANGELOG section %s is empty", version)
	}
	for _, want := range []string{"Added", "Changed"} {
		if !strings.Contains(section, "### "+want) {
			t.Errorf("CHANGELOG section %s is missing '### %s'", version, want)
		}
	}
}

func TestMakefileUsesVersionFile(t *testing.T) {
	makefile := readFile(t, "Makefile")
	if !strings.Contains(makefile, `VERSION ?= $(shell cat VERSION`) {
		t.Error("Makefile does not default VERSION from the VERSION file")
	}
	for _, target := range []string{"p8-acceptance:", "release:"} {
		if !strings.Contains(makefile, target) {
			t.Errorf("Makefile is missing target %q", target)
		}
	}
}

func TestReleaseScriptUsesVersionAndShipsMetadata(t *testing.T) {
	script := readFile(t, "deploy/release.sh")
	for _, want := range []string{
		`"$repo/VERSION"`,
		"CHANGELOG.md",
		`printf '%s\n' "$version" >"$root/VERSION"`,
		"SHA256SUMS",
		"MANIFEST.json",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy/release.sh is missing %q", want)
		}
	}
}

func TestDeploymentChecklistCoversLifecycle(t *testing.T) {
	deploy := readFile(t, "docs/DEPLOY.md")
	heading := "## 7. 端到端上线验收演练（P8 检查单）"
	start := strings.Index(deploy, heading)
	if start < 0 {
		t.Fatalf("docs/DEPLOY.md is missing the P8 acceptance checklist heading")
	}
	end := strings.Index(deploy[start+len(heading):], "\n## ")
	if end < 0 {
		t.Fatal("cannot find the end of the P8 acceptance checklist section")
	}
	section := deploy[start : start+len(heading)+end]

	for _, want := range []string{
		"ACME", "存储", "续期", "告警",
		"deploy/install.sh", "warden-server drill", "restore-drill", "alert-test",
		"make p8-acceptance", "真实 ACME", "本地 CA",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("P8 checklist is missing %q", want)
		}
	}
	if !strings.Contains(section, "验收记录表") {
		t.Error("P8 checklist is missing the acceptance record table")
	}
}

func TestReleaseDocsAndReadmePointAtUnifiedVersion(t *testing.T) {
	release := readFile(t, "docs/RELEASE.md")
	for _, want := range []string{"VERSION", "CHANGELOG.md", "make p8-acceptance"} {
		if !strings.Contains(release, want) {
			t.Errorf("docs/RELEASE.md is missing %q", want)
		}
	}

	readme := readFile(t, "README.md")
	for _, want := range []string{"VERSION", "CHANGELOG.md", "make p8-acceptance"} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md is missing %q", want)
		}
	}
}

func TestP8AcceptanceScriptAndCIWiring(t *testing.T) {
	info, err := os.Stat(filepath.Join(repoRoot, "deploy/tests/p8-acceptance.sh"))
	if err != nil {
		t.Fatalf("stat p8-acceptance.sh: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Error("deploy/tests/p8-acceptance.sh is not executable")
	}

	script := readFile(t, "deploy/tests/p8-acceptance.sh")
	for _, want := range []string{
		"warden-server", "drill", "alert-test", "release.sh", "SHA256SUMS", "doctor",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("p8-acceptance.sh is missing %q", want)
		}
	}

	ci := readFile(t, ".github/workflows/ci.yml")
	if !strings.Contains(ci, "make p8-acceptance") {
		t.Error("CI does not run `make p8-acceptance`")
	}
}
