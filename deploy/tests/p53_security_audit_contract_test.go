package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestSecurityAuditReferencesRealTests keeps docs/security-audit.md honest.
// Every `TestFoo` named in the audit matrix must resolve to a real test
// function under internal/. The p51 report referenced three tests that never
// landed, so a reader could not tell which rows were actually guarded.
func TestSecurityAuditReferencesRealTests(t *testing.T) {
	doc := readFile(t, "docs/security-audit.md")

	defined := map[string]string{}
	err := filepath.WalkDir(filepath.Join(repoRoot, "internal"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]*)\(`).FindAllStringSubmatch(string(data), -1) {
			defined[match[1]] = path
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal tests: %v", err)
	}

	names := map[string]struct{}{}
	for _, match := range regexp.MustCompile(`\bTest[A-Z][A-Za-z0-9_]*`).FindAllString(doc, -1) {
		names[match] = struct{}{}
	}
	if len(names) == 0 {
		t.Fatal("docs/security-audit.md names no tests")
	}
	for name := range names {
		if _, ok := defined[name]; !ok {
			t.Errorf("docs/security-audit.md references %s, which is not defined in internal/**/*_test.go", name)
		}
	}
}

// TestSecurityAuditFollowUpCoverage pins the branches added by cw-next-sec and
// the single fullchain implementation, so they cannot silently regress.
func TestSecurityAuditFollowUpCoverage(t *testing.T) {
	doc := readFile(t, "docs/security-audit.md")
	for _, want := range []string{
		"## 后续覆盖复核（cw-next-sec）",
		"TestValidateLeafRejectsUnknownEKUAndMalformedEd25519",
		"TestValidateLeafProfileNilAndMatchPrivateKeyNonSigner",
		"TestValidateValidityRejectsZeroWindow",
		"TestParsePrivateKeyAcceptsLegacyEncodings",
		"TestParsePrivateKeyRejectsMalformedPEMBlock",
		"TestValidateIssuedRejectsUntrustedChain",
		"TestHasServerAuth",
		"certrepo.validateFullchain",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/security-audit.md is missing %q", want)
		}
	}

	certrepo := readFile(t, "internal/certrepo/certrepo.go")
	if !strings.Contains(certrepo, "func validateFullchain(") {
		t.Error("internal/certrepo/certrepo.go has no validateFullchain helper")
	}
	if !strings.Contains(certrepo, "validateFullchain(leaf, chainCerts, fullchain)") {
		t.Error("validateIssued does not call validateFullchain; the helper may be dead code again")
	}
	if strings.Count(certrepo, "validateFullchain(") < 2 {
		t.Error("validateFullchain is only declared, never called")
	}

	for _, artifact := range []string{
		"internal/certutil/sec_iter_test.go",
		"internal/acme/sec_iter_test.go",
		"docs/acceptance/cw-next-sec.md",
	} {
		if _, err := os.Stat(filepath.Join(repoRoot, artifact)); err != nil {
			t.Errorf("missing security follow-up test %s: %v", artifact, err)
		}
	}

	acceptance := readFile(t, "docs/acceptance/cw-next-sec.md")
	for _, want := range []string{
		"e66b418",
		"go build ./...",
		"go vet ./...",
		"go test ./... -count=1",
		"make docs-consistency",
		"TestValidateIssuedRejectsUntrustedChain",
		"validateFullchain",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("docs/acceptance/cw-next-sec.md is missing %q", want)
		}
	}

	unreleased := sectionBetween(t, readFile(t, "CHANGELOG.md"), "## [Unreleased]", "## [v")
	if !strings.Contains(unreleased, "（cw-next-sec）") {
		t.Error("CHANGELOG [Unreleased] is missing a （cw-next-sec） entry")
	}
	if !strings.Contains(unreleased, "(docs/acceptance/cw-next-sec.md)") {
		t.Error("CHANGELOG （cw-next-sec） entry does not link the acceptance report")
	}
}
