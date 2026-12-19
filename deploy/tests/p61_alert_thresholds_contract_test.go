package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type alertRuleFileDoc struct {
	Rules []struct {
		Name       string `yaml:"name"`
		DaysBefore int    `yaml:"days_before"`
		Severity   string `yaml:"severity"`
	} `yaml:"rules"`
}

type prometheusRulesDoc struct {
	Groups []struct {
		Name  string `yaml:"name"`
		Rules []struct {
			Alert  string            `yaml:"alert"`
			Expr   string            `yaml:"expr"`
			For    string            `yaml:"for"`
			Labels map[string]string `yaml:"labels"`
		} `yaml:"rules"`
	} `yaml:"groups"`
}

// TestP61AlertThresholdsContract pins the one-page threshold matrix to the
// files that actually enforce it. Changing a threshold in the bundled rule
// ladder, Prometheus rules, Alertmanager routes, or check defaults without
// updating docs/alert-thresholds.md (and its links) fails here.
func TestP61AlertThresholdsContract(t *testing.T) {
	doc := readFile(t, "docs/alert-thresholds.md")
	for _, want := range []string{
		"# 告警阈值速查（webhook / check / Prometheus）",
		"| `expiring-30d` | 30 | `info` |",
		"| `expiring-14d` | 14 | `warning` |",
		"| `expiring-7d` | 7 | `critical` |",
		"| `expiring-1d` | 1 | `critical` |",
		"默认（不带 `--rules-file`） | 14 天 | 3 天",
		"`--rules-file` 默认阶梯（30/14/7/1） | 30 天 | 7 天",
		"`--warn-days` / `--critical-days`",
		"7d12h",
		"6d23h",
		"6h 内有失败，且 1h 内无新增",
		"失败次数 `>=3`",
		"24h 内无任何续期尝试",
		"10m 内尝试 `>20` 次",
		"5xx 比例 `>1%` 且 `<=5%`",
		"`repeat_interval`",
		"make alert-threshold-drill",
		"deploy/tests/alert-thresholds.sh",
		"TestP61AlertThresholdDrill",
		"TestP61AlertThresholdsContract",
		"docs/coordinator/00-overview.md",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/alert-thresholds.md is missing %q", want)
		}
	}

	var bundled alertRuleFileDoc
	if err := yaml.Unmarshal([]byte(readFile(t, "deploy/examples/alert-rules.yaml")), &bundled); err != nil {
		t.Fatalf("parse deploy/examples/alert-rules.yaml: %v", err)
	}
	wantRules := []struct {
		name       string
		daysBefore int
		severity   string
	}{
		{"expiring-30d", 30, "info"},
		{"expiring-14d", 14, "warning"},
		{"expiring-7d", 7, "critical"},
		{"expiring-1d", 1, "critical"},
	}
	if len(bundled.Rules) != len(wantRules) {
		t.Fatalf("deploy/examples/alert-rules.yaml has %d rules, want %d", len(bundled.Rules), len(wantRules))
	}
	for i, want := range wantRules {
		got := bundled.Rules[i]
		if got.Name != want.name || got.DaysBefore != want.daysBefore || got.Severity != want.severity {
			t.Errorf("bundled rule[%d] = %+v, want %+v", i, got, want)
		}
	}

	var prom prometheusRulesDoc
	if err := yaml.Unmarshal([]byte(readFile(t, "deploy/prometheus/certwarden.rules.yaml")), &prom); err != nil {
		t.Fatalf("parse deploy/prometheus/certwarden.rules.yaml: %v", err)
	}
	seenAlerts := 0
	tierSev := map[string]string{"L1": "info", "L2": "warning", "L3": "critical"}
	for _, group := range prom.Groups {
		for _, rule := range group.Rules {
			seenAlerts++
			if !strings.Contains(doc, "`"+rule.Alert+"`") {
				t.Errorf("docs/alert-thresholds.md does not document alert %s", rule.Alert)
			}
			if rule.Labels["service"] != "certwarden" {
				t.Errorf("%s service label = %q, want certwarden", rule.Alert, rule.Labels["service"])
			}
			if want := tierSev[rule.Labels["tier"]]; want == "" || rule.Labels["severity"] != want {
				t.Errorf("%s tier/severity = %q/%q, want a known pair", rule.Alert, rule.Labels["tier"], rule.Labels["severity"])
			}
		}
	}
	if seenAlerts < 20 {
		t.Fatalf("deploy/prometheus/certwarden.rules.yaml has only %d alerts; threshold matrix not exercised", seenAlerts)
	}

	rawProm := readFile(t, "deploy/prometheus/certwarden.rules.yaml")
	for _, want := range []string{
		"certwarden_certificate_expiry_seconds < 30 * 24 * 3600",
		"certwarden_certificate_expiry_seconds >= 14 * 24 * 3600",
		"certwarden_certificate_expiry_seconds < 14 * 24 * 3600",
		"certwarden_certificate_expiry_seconds >= 3 * 24 * 3600",
		"certwarden_certificate_expiry_seconds < 3 * 24 * 3600",
		"> 0.01",
		"<= 0.05",
		"> 0.05",
		`increase(certwarden_renewals_total{result="failed"}[6h]) > 0`,
		`increase(certwarden_renewals_total{result="failed"}[1h]) > 0`,
		`increase(certwarden_renewals_total{result="failed"}[6h]) < 3`,
		`increase(certwarden_renewals_total{result="failed"}[6h]) >= 3`,
		"certwarden_certificate_expiry_seconds < 7 * 24 * 3600",
		"sum(increase(certwarden_renewals_total[10m])) > 20",
		"clamp_min(sum(certwarden_certificates_total{status=\"active\"}), 1)",
		"> 0.1",
		"sum(certwarden_certificates_total{status=\"active\"}) >= 50000",
		"sum(certwarden_certificates_total{status=\"active\"}) >= 100000",
		"max_over_time(certwarden_scheduler_tick_seconds[10m]) > 30",
		"time() - certwarden_agent_last_seen_seconds > 900",
	} {
		if !strings.Contains(rawProm, want) {
			t.Errorf("deploy/prometheus/certwarden.rules.yaml is missing threshold %q", want)
		}
	}

	checkImpl := readFile(t, "cmd/warden-server/check.go")
	for _, pattern := range []string{
		`defaultCheckWarnDays\s*=\s*14`,
		`defaultCheckCriticalDays\s*=\s*3`,
		`"rules-file"`,
	} {
		if !regexp.MustCompile(pattern).MatchString(checkImpl) {
			t.Errorf("cmd/warden-server/check.go does not match %q", pattern)
		}
	}

	am := readFile(t, "deploy/monitoring/alertmanager.yml")
	for _, want := range []string{
		`matchers: ['service="certwarden"', 'tier="L3"']`,
		"receiver: certwarden-oncall",
		`matchers: ['service="certwarden"', 'tier="L2"']`,
		`matchers: ['service="certwarden"', 'tier="L1"']`,
		"repeat_interval: 1h",
		"repeat_interval: 4h",
		"repeat_interval: 12h",
		`source_matchers: ['tier="L3"']`,
		`target_matchers: ['tier=~"L1|L2"']`,
		`source_matchers: ['tier="L2"']`,
		`target_matchers: ['tier="L1"']`,
		"equal: [scenario, service]",
	} {
		if !strings.Contains(am, want) {
			t.Errorf("deploy/monitoring/alertmanager.yml is missing %q", want)
		}
	}

	for _, path := range []string{
		"docs/alerting.md",
		"docs/RUNBOOK.md",
		"docs/runbook-alert-escalation.md",
		"docs/MONITORING.md",
		"README.md",
	} {
		if !strings.Contains(readFile(t, path), "alert-thresholds.md") {
			t.Errorf("%s does not link docs/alert-thresholds.md", path)
		}
	}

	makefile := readFile(t, "Makefile")
	if !strings.Contains(makefile, "\nalert-threshold-drill:\n") ||
		!strings.Contains(makefile, "bash deploy/tests/alert-thresholds.sh") {
		t.Error("Makefile is missing the alert-threshold-drill target wired to deploy/tests/alert-thresholds.sh")
	}

	const scriptPath = "deploy/tests/alert-thresholds.sh"
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"TestP61AlertThresholdDrill",
		"TestP61AlertThresholdsContract",
		"--rules-file",
		"--warn-days 3 --critical-days 7",
		`say "all checks passed"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("%s is missing %q", scriptPath, want)
		}
	}
	info, err := os.Stat(filepath.Join(repoRoot, scriptPath))
	if err != nil {
		t.Fatalf("stat %s: %v", scriptPath, err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("%s is not executable", scriptPath)
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p61-par-ops",
		"docs/acceptance/p61-par-ops.md",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p61-par-ops.md")
	for _, want := range []string{
		"# P61 验收：运维/告警阈值文档与基准刷新",
		"p61-par-ops",
		"b3d4fa6",
		"TestP61AlertThresholdDrill",
		"TestP61AlertThresholdsContract",
		"make alert-threshold-drill",
		"make bench",
		"docs/benchmarks.md",
	} {
		if !strings.Contains(acceptance, want) {
			t.Errorf("docs/acceptance/p61-par-ops.md is missing %q", want)
		}
	}
}
