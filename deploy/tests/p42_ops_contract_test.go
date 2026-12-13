package tests

import (
	"strings"
	"testing"
)

// TestP42DashboardTelemetryReconciliation locks the operator-facing contract
// between the dashboard page and /metrics. The code paths are unit-tested in
// internal/inventory; this test keeps the docs and metric names from drifting.
func TestP42DashboardTelemetryReconciliation(t *testing.T) {
	runbook := readFile(t, "docs/RUNBOOK.md")
	for _, want := range []string{
		"### 3.1 每周生命周期演练",
		"### 4.1 到期看板与 telemetry 对账",
		"certwarden_dashboard_certificates_total",
		"certwarden_dashboard_drift_total",
		"certwarden_certificate_expiry_seconds",
		"certwarden-drill.timer",
		"days_left = ceil(expiry_seconds/86400)",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/RUNBOOK.md is missing %q", want)
		}
	}

	prometheus := readFile(t, "deploy/prometheus/README.md")
	for _, want := range []string{
		"certwarden_dashboard_certificates_total",
		"certwarden_dashboard_drift_total",
		"已吊销证书不产生序列",
		"dashboard.Evaluate",
	} {
		if !strings.Contains(prometheus, want) {
			t.Errorf("deploy/prometheus/README.md is missing %q", want)
		}
	}

	monitoring := readFile(t, "docs/MONITORING.md")
	for _, want := range []string{
		"certwarden_dashboard_certificates_total",
		"certwarden_dashboard_drift_total",
		"dashboard.refresh_interval",
	} {
		if !strings.Contains(monitoring, want) {
			t.Errorf("docs/MONITORING.md is missing %q", want)
		}
	}
	if strings.Contains(monitoring, "serve` 尚未按") {
		t.Error("docs/MONITORING.md still claims serve does not refresh expiry series")
	}
}
