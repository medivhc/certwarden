package tests

import (
	"strings"
	"testing"
)

// TestP48NextAgentTelemetryContract locks the operator-facing agent lifecycle
// telemetry contract. The production projection is unit/integration tested in
// internal/inventory and internal/integration; this test keeps the metric
// names, revocation semantics, and release documents from drifting apart.
func TestP48NextAgentTelemetryContract(t *testing.T) {
	prometheus := readFile(t, "deploy/prometheus/README.md")
	for _, want := range []string{
		"certwarden_agents_total",
		"certwarden_agent_last_seen_seconds",
		"已吊销/删除 agent 不产生序列",
		"dashboard.refresh_interval",
	} {
		if !strings.Contains(prometheus, want) {
			t.Errorf("deploy/prometheus/README.md is missing %q", want)
		}
	}

	monitoring := readFile(t, "docs/MONITORING.md")
	for _, want := range []string{
		"certwarden_agents_total",
		"certwarden_agent_last_seen_seconds",
		"已吊销 agent",
		"CertwardenAgentStale",
	} {
		if !strings.Contains(monitoring, want) {
			t.Errorf("docs/MONITORING.md is missing %q", want)
		}
	}

	runbook := readFile(t, "docs/RUNBOOK.md")
	for _, want := range []string{
		"### 4.1 到期看板与 telemetry 对账",
		"certwarden_agents_total",
		"certwarden_agent_last_seen_seconds",
		"status=\"revoked\"",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/RUNBOOK.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p48-next-agent-telemetry.md")
	for _, want := range []string{
		"TestAgentTelemetryFollowsRevocation",
		"TestAgentLifecycleMetricsReplaceSeries",
		"SetAgentLastSeenSeries",
		"整族替换",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("acceptance report is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p48-next",
		"certwarden_agents_total",
		"certwarden_agent_last_seen_seconds",
		"docs/acceptance/p48-next-agent-telemetry.md",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"docs/acceptance/p48-next-agent-telemetry.md",
		"certwarden_agents_total{status}",
		"certwarden_agent_last_seen_seconds{agent}",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}
}
