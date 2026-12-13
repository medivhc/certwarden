package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP45SecurityHardening keeps the p45 rotation/alerting hardening from
// regressing. In particular, agent-supplied days_left must never become a
// trusted input, and a renewal failure must still alert when the certificate
// row or the terminal renewal write is unavailable.
func TestP45SecurityHardening(t *testing.T) {
	renewal := readFile(t, "internal/renewal/renewal.go")
	for _, want := range []string{
		"daysLeft is advisory and intentionally ignored",
		"persistErr := s.store.UpdateRenewal(ctx, r)",
		"notifyFailure(ctx, r, cert, alertCause, now)",
		"cert may be nil",
	} {
		if !strings.Contains(renewal, want) {
			t.Errorf("internal/renewal/renewal.go is missing %q", want)
		}
	}

	distribution := readFile(t, "internal/distribution/service.go")
	for _, want := range []string{
		"daysLeft is advisory and intentionally ignored",
		"daysLeft = int(math.Ceil(cert.NotAfter.Sub(now).Hours() / 24))",
		"daysLeft > 7",
	} {
		if !strings.Contains(distribution, want) {
			t.Errorf("internal/distribution/service.go is missing %q", want)
		}
	}

	for _, doc := range []string{
		"docs/acceptance/p45-security-hardening.md",
		"internal/renewal/hardening_test.go",
		"internal/integration/renewal_request_security_test.go",
	} {
		if _, err := os.Stat(filepath.Join(repoRoot, doc)); err != nil {
			t.Errorf("missing p45 artifact %s: %v", doc, err)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p45-security-hardening.md")
	for _, want := range []string{
		"证书轮换与失败告警安全加固",
		"TestRequestFromAgentRateLimitAndCriticalBypass",
		"TestAgentRenewalCooldownUsesServerDerivedExpiry",
		"TestFailureAlertSurvivesCertificateLookupError",
		"TestFailureAlertSurvivesPersistError",
		"复现",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("docs/acceptance/p45-security-hardening.md is missing %q", want)
		}
	}

	design := readFile(t, "docs/DESIGN.md")
	if !strings.Contains(design, "客户端 `days_left` 仅作参考") {
		t.Error("docs/DESIGN.md does not document that days_left is advisory")
	}
	openapi := readFile(t, "docs/openapi.yaml")
	if !strings.Contains(openapi, "Advisory client hint") {
		t.Error("docs/openapi.yaml does not document that days_left is advisory")
	}
	alerting := readFile(t, "docs/alerting.md")
	for _, want := range []string{
		"persist failure",
		"省略 `days_left`/`not_after`",
	} {
		if !strings.Contains(alerting, want) {
			t.Errorf("docs/alerting.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	unreleased := sectionBefore(changelog, "## [v1.0.0]", t)
	for _, want := range []string{
		"证书轮换与失败告警安全加固（p45）",
		"docs/acceptance/p45-security-hardening.md",
	} {
		if !strings.Contains(unreleased, want) {
			t.Errorf("CHANGELOG Unreleased is missing %q", want)
		}
	}
}
