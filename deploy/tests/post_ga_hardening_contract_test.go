package tests

import (
	"strings"
	"testing"
)

// TestPostGAHardeningGates locks the p36 hardening work into the release
// tooling: pinned lint/security versions, zero-warning policy, CI wiring,
// Go toolchain baseline, and the signed acceptance report.
func TestPostGAHardeningGates(t *testing.T) {
	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"STATICCHECK_VERSION ?= v0.8.2",
		"GOSEC_VERSION ?= v2.30.0",
		"GOVULNCHECK_VERSION ?= v1.11.0",
		"lint: $(TOOLS_BIN)/staticcheck",
		"security-scan: $(TOOLS_BIN)/gosec $(TOOLS_BIN)/govulncheck",
		"-nosec-require-justification -nosec-require-rules",
		"ga-acceptance: lint security-scan",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	ci := readFile(t, ".github/workflows/ci.yml")
	for _, want := range []string{"make lint", "make security-scan"} {
		if !strings.Contains(ci, want) {
			t.Errorf(".github/workflows/ci.yml does not run %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make lint",
		"make security-scan",
		"docs/acceptance/p36-post-ga-hardening.md",
		"git ls-remote --tags origin 'v1.0.0*'",
		"git tag -f",
		"git push --force",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	gomod := readFile(t, "go.mod")
	for _, want := range []string{"go 1.26.0", "toolchain go1.26.12"} {
		if !strings.Contains(gomod, want) {
			t.Errorf("go.mod is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"GA 门禁复检",
		"GA 候选回归与契约收尾（p37）",
		"X-CW-Agent",
		"docs/acceptance/p37-ga-polish.md",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	releaseDoc := readFile(t, "docs/RELEASE.md")
	for _, want := range []string{
		"git ls-remote --tags origin 'v1.0.0*'",
		"已发布",
		"patch 版本",
	} {
		if !strings.Contains(releaseDoc, want) {
			t.Errorf("docs/RELEASE.md is missing %q", want)
		}
	}

	report := readFile(t, "docs/acceptance/p36-post-ga-hardening.md")
	for _, want := range []string{
		"make lint",
		"make security-scan",
		"gosec",
		"govulncheck",
		"p36-post-ga-hardening",
		"复检基线",
		"2b44807",
		"TestGAPolishDocsAndReport",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("p36 acceptance report is missing %q", want)
		}
	}
}
