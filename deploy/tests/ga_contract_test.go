package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotationDrillScriptAndWiring(t *testing.T) {
	script := requireExecutable(t, "deploy/rotation-drill.sh")
	for _, want := range []string{
		"drill --work-dir", "--renewals", "rotation-report.json", "rotation-report.md",
		"privkey.pem.enc", "total_rotations", "simulated_at", "expiry_simulated",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("rotation-drill.sh is missing %q", want)
		}
	}
	if !strings.Contains(readFile(t, "cmd/warden-server/drill.go"), `"renewals"`) {
		t.Error("drill command does not expose --renewals")
	}
	if !strings.Contains(readFile(t, "internal/drill/drill.go"), "Renewals int") {
		t.Error("drill options do not expose Renewals")
	}
	for _, want := range []string{"SimulatedAt", "RenewedDueAt", "RenewBeforeHours"} {
		if !strings.Contains(readFile(t, "internal/drill/drill.go"), want) {
			t.Errorf("drill report is missing %s", want)
		}
	}
	drillDoc := readFile(t, "docs/drill.md")
	for _, want := range []string{"到期模拟", "rotation-drill.sh", "expiry_simulated", "simulated_at"} {
		if !strings.Contains(drillDoc, want) {
			t.Errorf("docs/drill.md is missing %q", want)
		}
	}
	makefile := readFile(t, "Makefile")
	if !strings.Contains(makefile, "rotation-drill:") {
		t.Error("Makefile is missing the rotation-drill target")
	}
	if !strings.Contains(makefile, "ga-acceptance:") {
		t.Error("Makefile is missing the ga-acceptance target")
	}
	if !strings.Contains(readFile(t, ".github/workflows/ci.yml"), "make rotation-drill") {
		t.Error("CI does not run make rotation-drill")
	}
}

func TestMonitoringStackAndIntegration(t *testing.T) {
	for _, file := range []string{
		"deploy/monitoring/prometheus.yml",
		"deploy/monitoring/alertmanager.yml",
		"deploy/monitoring/compose.yaml",
		"deploy/monitoring/README.md",
		"deploy/monitoring/receiver/main.go",
		"deploy/monitoring/receiver/Dockerfile",
		"deploy/monitoring/config_test.go",
	} {
		if _, err := os.Stat(filepath.Join(repoRoot, file)); err != nil {
			t.Errorf("missing %s: %v", file, err)
		}
	}
	script := requireExecutable(t, "deploy/tests/monitoring-integration.sh")
	for _, want := range []string{
		"test -count=1 ./deploy/monitoring", "alert-test", "alertmanager", "alertmanager.yml",
		"MONITORING_STACK",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("monitoring-integration.sh is missing %q", want)
		}
	}
	alertmanager := readFile(t, "deploy/monitoring/alertmanager.yml")
	for _, want := range []string{`tier="L1"`, `tier="L2"`, `tier="L3"`, "inhibit_rules"} {
		if !strings.Contains(alertmanager, want) {
			t.Errorf("alertmanager.yml is missing %q", want)
		}
	}
	ci := readFile(t, ".github/workflows/ci.yml")
	if !strings.Contains(ci, "make monitoring-integration") {
		t.Error("CI does not run make monitoring-integration")
	}
}

func TestDeploymentVerificationScriptAndWiring(t *testing.T) {
	script := requireExecutable(t, "deploy/verify-deployment.sh")
	for _, want := range []string{
		"install.sh", "serve --config", "/healthz", "/readyz", "/metrics",
		"/v1/admin/status", "agent", "alert-test", "deploy-report.json", "deploy-report.md",
		"SIGTERM",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("verify-deployment.sh is missing %q", want)
		}
	}
	makefile := readFile(t, "Makefile")
	for _, target := range []string{"verify-deployment:", "monitoring-integration:", "ga-acceptance:"} {
		if !strings.Contains(makefile, target) {
			t.Errorf("Makefile is missing %s", target)
		}
	}
	if !strings.Contains(readFile(t, ".github/workflows/ci.yml"), "make verify-deployment") {
		t.Error("CI does not run make verify-deployment")
	}
	if !strings.Contains(readFile(t, ".gitignore"), "/deploy/tests/out/") {
		t.Error(".gitignore does not ignore deploy/tests/out/")
	}
}

func TestGAIterationDocsDescribeWorkPackage(t *testing.T) {
	doc := readFile(t, "docs/GA-ITERATION.md")
	for _, want := range []string{
		"证书轮换演练", "监控告警接入", "部署一键化验证",
		"make rotation-drill", "make monitoring-integration", "make verify-deployment",
		"make ga-acceptance",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/GA-ITERATION.md is missing %q", want)
		}
	}
	if !strings.Contains(readFile(t, "docs/MONITORING.md"), "deploy/monitoring/") {
		t.Error("docs/MONITORING.md does not mention the monitoring stack")
	}
	if !strings.Contains(readFile(t, "deploy/README.md"), "make verify-deployment") {
		t.Error("deploy/README.md does not mention make verify-deployment")
	}
}
