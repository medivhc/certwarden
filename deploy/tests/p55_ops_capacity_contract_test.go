package tests

import (
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/telemetry"
)

// TestP55OpsCapacityContract keeps the p55 goal list, the new metric families,
// and the operator docs from drifting. The metrics themselves are covered by
// internal/telemetry, internal/inventory, internal/api and internal/renewal;
// this test only pins the documentation and catalog wiring.
func TestP55OpsCapacityContract(t *testing.T) {
	goals := readFile(t, "docs/ops-capacity.md")
	for _, want := range []string{
		"## 2. 目标",
		"## 3. 非目标",
		"certwarden_health_checks_total",
		"certwarden_alerts_total",
		"certwarden_alert_silences_total",
		"certwarden_renewal_duration_seconds",
		"pkg/protocol.Snapshot",
		"不改任务状态机",
	} {
		if !strings.Contains(goals, want) {
			t.Errorf("docs/ops-capacity.md is missing %q", want)
		}
	}

	telemetryDoc := readFile(t, "docs/TELEMETRY.md")
	for _, want := range []string{
		"`certwarden_health_checks_total` | counter | `status` | readiness endpoint | 每次探针 | ✅ 生产",
		"`certwarden_alerts_total` | gauge | `status` | serve inventory",
		"`certwarden_alert_silences_total` | gauge | — | serve inventory",
		"`certwarden_renewal_duration_seconds` | gauge | `result` | renewal scheduler",
		"### 3.3 告警生命周期",
		"### 3.4 续期耗时与超时",
		"`timeout`",
	} {
		if !strings.Contains(telemetryDoc, want) {
			t.Errorf("docs/TELEMETRY.md is missing %q", want)
		}
	}
	if strings.Contains(telemetryDoc, "- `certwarden_health_checks_total`") {
		t.Error("docs/TELEMETRY.md still lists health_checks_total as reserved")
	}

	monitoring := readFile(t, "docs/MONITORING.md")
	for _, want := range []string{
		"certwarden_alerts_total",
		"certwarden_alert_silences_total",
		"certwarden_renewal_duration_seconds",
		`certwarden_renewals_total{result="timeout"}`,
	} {
		if !strings.Contains(monitoring, want) {
			t.Errorf("docs/MONITORING.md is missing %q", want)
		}
	}

	dashboard := readFile(t, "docs/DASHBOARD.md")
	for _, want := range []string{
		"告警记录**不进入** `status.json`",
		"certwarden_alerts_total{status}",
		"certwarden_alert_silences_total",
	} {
		if !strings.Contains(dashboard, want) {
			t.Errorf("docs/DASHBOARD.md is missing %q", want)
		}
	}

	wired := map[string]bool{
		"certwarden_health_checks_total":      true,
		"certwarden_alerts_total":             true,
		"certwarden_alert_silences_total":     true,
		"certwarden_renewal_duration_seconds": true,
	}
	for _, doc := range telemetry.Catalog() {
		if want, ok := wired[doc.Name]; ok && doc.Wired != want {
			t.Errorf("%s Wired=%v, want %v", doc.Name, doc.Wired, want)
		}
	}
}
