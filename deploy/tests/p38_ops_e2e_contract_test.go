package tests

import (
	"strings"
	"testing"
)

// TestP38AlertScenarioMatrix locks the p38 ops e2e work into the release
// gates: the lifecycle target must run the baseline chain plus at least three
// independent ack/silence/recovery scenarios against the production stack.
func TestP38AlertScenarioMatrix(t *testing.T) {
	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"alert-lifecycle-e2e:",
		"-run 'TestLifecycle' -v ./internal/alerts",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	scenarios := readFile(t, "internal/alerts/e2e_scenarios_test.go")
	if got := strings.Count(scenarios, "func TestLifecycleScenario"); got < 3 {
		t.Fatalf("e2e scenario tests = %d, want at least 3", got)
	}
	for _, want := range []string{
		"store.Open(",
		"httptest.NewServer",
		"alerts.NewWebhook",
		"alerts.NewLifecycle",
		"TestLifecycleScenarioAckEscalationAndRestart",
		"TestLifecycleScenarioSilenceRecoveryAndExpiry",
		"TestLifecycleScenarioRenewalRecoveryAndReopen",
		"TestLifecycleScenarioCrossTierSilentSupersede",
		"Acknowledge",
		"Silence",
		"ReconcileExpiry",
		"ResolveRenewal",
	} {
		if !strings.Contains(scenarios, want) {
			t.Errorf("internal/alerts/e2e_scenarios_test.go is missing %q", want)
		}
	}
}

// TestP38EscalationRunbook keeps the standalone on-call decision tree linked
// from the operator docs and pinned to the lifecycle commands and semantics.
func TestP38EscalationRunbook(t *testing.T) {
	runbook := readFile(t, "docs/runbook-alert-escalation.md")
	for _, want := range []string{
		"# 告警处置与升级决策树（on-call）",
		"L1",
		"L2",
		"L3",
		"ack",
		"silence",
		"recovery",
		"certificate.recovered",
		"renewal.recovered",
		"不要用 `resolve` 代替恢复验证",
		"warden-server alerts ack",
		"warden-server alerts silence",
		"warden-server alerts resolve",
		"Prometheus",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/runbook-alert-escalation.md is missing %q", want)
		}
	}

	for _, entry := range []struct {
		file string
		want string
	}{
		{"docs/RUNBOOK.md", "runbook-alert-escalation.md"},
		{"docs/alerting.md", "runbook-alert-escalation.md"},
		{"docs/CLI.md", "runbook-alert-escalation.md"},
		{"README.md", "docs/runbook-alert-escalation.md"},
	} {
		if !strings.Contains(readFile(t, entry.file), entry.want) {
			t.Errorf("%s does not link %q", entry.file, entry.want)
		}
	}
}

// TestP38DocsAndReport ensures the changelog, GA notes, checklist and signed
// report all point at the p38 scenario matrix and escalation runbook.
func TestP38DocsAndReport(t *testing.T) {
	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p38",
		"docs/runbook-alert-escalation.md",
		"docs/acceptance/p38-ga-ops-e2e.md",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	notes := readFile(t, "docs/RELEASE-NOTES-GA.md")
	for _, want := range []string{
		"p29–p38",
		"p38",
		"runbook-alert-escalation.md",
		"acceptance/p38-ga-ops-e2e.md",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("docs/RELEASE-NOTES-GA.md is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"docs/acceptance/p38-ga-ops-e2e.md",
		"跨档位静默关闭",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	report := readFile(t, "docs/acceptance/p38-ga-ops-e2e.md")
	for _, want := range []string{
		"# p38 GA ops e2e 验收报告",
		"p38-ga-ops-e2e",
		"TestLifecycleScenarioAckEscalationAndRestart",
		"TestLifecycleScenarioSilenceRecoveryAndExpiry",
		"TestLifecycleScenarioRenewalRecoveryAndReopen",
		"TestLifecycleScenarioCrossTierSilentSupersede",
		"make alert-lifecycle-e2e",
		"make docs-consistency",
		"已知限制",
		"签字",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("docs/acceptance/p38-ga-ops-e2e.md is missing %q", want)
		}
	}
}
