package tests

import (
	"strings"
	"testing"
)

// TestP46PostMergeRegression keeps the post-merge regression scenarios, their
// Makefile entry, the refreshed GA notes and the acceptance report wired
// together. The scenarios are the only executable proof that p42 dashboard /
// telemetry reconciliation still agrees with the p45 rotation hardening.
func TestP46PostMergeRegression(t *testing.T) {
	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"post-merge-regression:",
		"^TestPostMerge",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	scenarios := readFile(t, "internal/integration/post_merge_regression_test.go")
	for _, want := range []string{
		"TestPostMergeDashboardTelemetryLifecycleReconcile",
		"TestPostMergeForgedAgentHintKeepsDashboardOnServerExpiry",
		"TestPostMergeRenewalFailureAlertReachesDashboard",
		"certwarden_dashboard_certificates_total",
		"ErrRateLimited",
		"renewal.failed",
	} {
		if !strings.Contains(scenarios, want) {
			t.Errorf("post_merge_regression_test.go is missing %q", want)
		}
	}

	notes := readFile(t, "docs/RELEASE-NOTES-GA.md")
	for _, want := range []string{
		"p29–p46",
		"acceptance/p46-post-merge-regression.md",
		"make post-merge-regression",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("docs/RELEASE-NOTES-GA.md is missing %q", want)
		}
	}
	if strings.Contains(notes, "静态页发布仍待接线") {
		t.Error("docs/RELEASE-NOTES-GA.md still lists dashboard publishing as unwired")
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p46",
		"post_merge_regression_test.go",
		"docs/acceptance/p46-post-merge-regression.md",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	if !strings.Contains(checklist, "docs/acceptance/p46-post-merge-regression.md") {
		t.Error("RELEASE-CHECKLIST.md does not link the p46 acceptance report")
	}

	report := readFile(t, "docs/acceptance/p46-post-merge-regression.md")
	for _, want := range []string{
		"# P46 合并后整合回归",
		"p46-post-merge-regression",
		"make post-merge-regression",
		"make docs-consistency",
		"TestPostMergeDashboardTelemetryLifecycleReconcile",
		"TestPostMergeForgedAgentHintKeepsDashboardOnServerExpiry",
		"TestPostMergeRenewalFailureAlertReachesDashboard",
		"遗留风险",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("p46 acceptance report is missing %q", want)
		}
	}
}
