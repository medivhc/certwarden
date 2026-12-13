package tests

import (
	"fmt"
	"strings"
	"testing"
)

// TestAlertScenarioTablesStayInSync keeps the `alert-test` preset list in the
// source, RUNBOOK table, CLI scenario list, and MONITORING scenario matrix
// aligned, and checks that the alerting self-check keeps pointing at the same
// presets. MONITORING previously omitted `expiry` and claimed every preset
// emitted `renewal.failed`, even though `expiry` emits
// `certificate.expiring`.
func TestAlertScenarioTablesStayInSync(t *testing.T) {
	scenarios := readFile(t, "cmd/warden-server/alert_scenarios.go")
	runbook := readFile(t, "docs/RUNBOOK.md")
	cli := readFile(t, "docs/CLI.md")
	monitoring := readFile(t, "docs/MONITORING.md")
	alerting := readFile(t, "docs/alerting.md")

	names := alertScenarioNames(t, scenarios)
	if len(names) < 6 {
		t.Fatalf("alertScenarioOrder has %d presets, want at least 6: %v", len(names), names)
	}
	rows := runbookScenarioRows(t, runbook)

	for _, name := range names {
		if !strings.Contains(scenarios, `"`+name+`"`) {
			t.Errorf("alert_scenarios.go no longer defines %q", name)
		}
		if !strings.Contains(runbook, name) {
			t.Errorf("docs/RUNBOOK.md does not document scenario %q", name)
		}
		if !strings.Contains(cli, name) {
			t.Errorf("docs/CLI.md does not document scenario %q", name)
		}
		if !strings.Contains(monitoring, "`"+name+"`") {
			t.Errorf("docs/MONITORING.md does not document scenario %q", name)
		}

		row, ok := rows[name]
		if !ok {
			t.Errorf("docs/RUNBOOK.md scenario table is missing %q", name)
			continue
		}
		typ, severity, days := row[0], row[1], row[2]
		wantType := "renewal.failed"
		if name == "expiry" {
			wantType = "certificate.expiring"
		}
		if typ != wantType {
			t.Errorf("RUNBOOK scenario %q type = %q, want %q", name, typ, wantType)
		}
		wantScenarioRow := fmt.Sprintf("| `%s` | `%s` | %s |", name, severity, days)
		if !strings.Contains(monitoring, wantScenarioRow) {
			t.Errorf("MONITORING scenario table is missing/mismatched row %q", wantScenarioRow)
		}
	}

	if !strings.Contains(runbook, "告警/轮换链路") {
		t.Error("docs/RUNBOOK.md section 6 no longer mentions the alert/rotation chain scenario")
	}
	if !strings.Contains(runbook, "certificate.expiring") {
		t.Error("docs/RUNBOOK.md scenario table is missing the expiry payload type")
	}
	// Normalize wrapped prose so a stale sentence cannot evade the check just
	// because the old phrase was split across two source lines.
	normalizedMonitoring := strings.Join(strings.Fields(monitoring), " ")
	if strings.Contains(normalizedMonitoring, "仍是当前生产唯一会发的 `renewal.failed`") {
		t.Error("docs/MONITORING.md still claims renewal.failed is the only production event type")
	}
	if !strings.Contains(normalizedMonitoring, "`certificate.expiring`") {
		t.Error("docs/MONITORING.md scenario section no longer distinguishes certificate.expiring")
	}
	for _, eventType := range []string{"`certificate.expiring`", "`renewal.failed`"} {
		if !strings.Contains(alerting, eventType) {
			t.Errorf("docs/alerting.md no longer documents event type %s", eventType)
		}
	}
	if !strings.Contains(alerting, "--list-scenarios") {
		t.Error("docs/alerting.md self-check no longer points at alert-test --list-scenarios")
	}
}

func alertScenarioNames(t *testing.T, source string) []string {
	t.Helper()
	const marker = "var alertScenarioOrder = []string{"
	start := strings.Index(source, marker)
	if start < 0 {
		t.Fatalf("alert_scenarios.go is missing %q", marker)
	}
	block := source[start+len(marker):]
	end := strings.Index(block, "}")
	if end < 0 {
		t.Fatal("alert_scenarios.go has an unterminated alertScenarioOrder block")
	}
	var names []string
	for _, part := range strings.Split(block[:end], ",") {
		name := strings.Trim(strings.TrimSpace(part), `"`)
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

func runbookScenarioRows(t *testing.T, runbook string) map[string][3]string {
	t.Helper()
	rows := make(map[string][3]string)
	inTable := false
	for _, line := range strings.Split(runbook, "\n") {
		if strings.HasPrefix(line, "SCENARIO") && strings.Contains(line, "TYPE") && strings.Contains(line, "SEVERITY") {
			inTable = true
			continue
		}
		if !inTable {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "```") || strings.TrimSpace(line) == "" {
			break
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		rows[fields[0]] = [3]string{fields[1], fields[2], fields[3]}
	}
	if len(rows) == 0 {
		t.Fatal("docs/RUNBOOK.md alert-test scenario table was not found")
	}
	return rows
}

// TestRunbookDocumentsConfigurableCheckThresholds locks the shared alert/check
// threshold contract: operators should be able to point check at the same
// rules file used by alerts.rules_file instead of copying day counts.
func TestRunbookDocumentsConfigurableCheckThresholds(t *testing.T) {
	check := readFile(t, "cmd/warden-server/check.go")
	help := readFile(t, "cmd/warden-server/help.go")
	runbook := readFile(t, "docs/RUNBOOK.md")
	cli := readFile(t, "docs/CLI.md")
	alerting := readFile(t, "docs/alerting.md")

	if !strings.Contains(check, `"rules-file"`) {
		t.Error("cmd/warden-server/check.go does not expose --rules-file")
	}
	if !strings.Contains(help, "--rules-file") {
		t.Error("check help does not document --rules-file")
	}
	for _, doc := range []struct {
		name string
		body string
	}{
		{"docs/RUNBOOK.md", runbook},
		{"docs/CLI.md", cli},
		{"docs/alerting.md", alerting},
	} {
		for _, want := range []string{"--rules-file", "alerts.rules_file"} {
			if !strings.Contains(doc.body, want) {
				t.Errorf("%s does not mention %q", doc.name, want)
			}
		}
	}
}

// TestRunbookUsesRealCLIErrorPrefix prevents the drill failure sample from
// drifting back to the old `warden-server: ...` prefix. The CLI prints
// `error: drill: ...` plus a `hint:` line.
func TestRunbookUsesRealCLIErrorPrefix(t *testing.T) {
	runbook := readFile(t, "docs/RUNBOOK.md")
	if strings.Contains(runbook, "warden-server: drill:") {
		t.Error("docs/RUNBOOK.md documents the old `warden-server:` error prefix")
	}
	if !strings.Contains(runbook, "error: drill:") {
		t.Error("docs/RUNBOOK.md drill failure sample is missing the real `error: drill:` line")
	}
	if !strings.Contains(runbook, "hint: rerun with --work-dir") {
		t.Error("docs/RUNBOOK.md drill failure sample is missing the CLI hint line")
	}
}

// TestOpsDrillDocsCoverThresholdsAndEscalation locks the one-command drill SOP
// to the script's actual skip semantics and to the alert threshold/escalation
// ladder. A desktop review found the docs claimed all three steps were `ok`
// even when `--skip-*` produced `skipped`, and the SOP had no quick reference
// for when to escalate a real alert observed during the drill.
func TestOpsDrillDocsCoverThresholdsAndEscalation(t *testing.T) {
	script := readFile(t, "deploy/ops-drill.sh")
	runbook := readFile(t, "docs/RUNBOOK.md")
	alerting := readFile(t, "docs/alerting.md")
	monitoring := readFile(t, "docs/MONITORING.md")

	for _, flag := range []string{"--skip-alert", "--skip-rotation", "--skip-bench"} {
		if !strings.Contains(script, flag) {
			t.Errorf("deploy/ops-drill.sh no longer supports %s", flag)
		}
	}
	for _, want := range []string{"skipped", "告警阈值", "升级路径", "on-call", "L1", "L2", "L3"} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/RUNBOOK.md §6.7 is missing %q", want)
		}
	}
	if strings.Contains(runbook, "三个步骤均为 `ok`") {
		t.Error("docs/RUNBOOK.md still claims all three steps are ok when --skip-* yields skipped")
	}
	for _, want := range []string{"阈值与升级路径", "on-call", "L3"} {
		if !strings.Contains(alerting, want) {
			t.Errorf("docs/alerting.md is missing %q", want)
		}
	}
	for _, want := range []string{"14–30", "3–14", "升级路径"} {
		if !strings.Contains(monitoring, want) {
			t.Errorf("docs/MONITORING.md is missing %q", want)
		}
	}
}

// TestDrillScriptsUsePerRunDirectories guards the idempotency contract: each
// invocation must create a new timestamped run directory instead of replaying
// a previous worker/seed state from the same --stage/--work-dir.
func TestDrillScriptsUsePerRunDirectories(t *testing.T) {
	cases := map[string][]string{
		"deploy/drill.sh": {
			`run-$stamp`,
			`drill_dir="$stage/var/lib/certwarden-drill/run-$stamp"`,
		},
		"deploy/rotation-drill.sh": {
			`work="$work_root/run-$stamp"`,
		},
		"deploy/recovery-drill.sh": {
			`seed_dir="$work/seed-$stamp"`,
			`restore_dir="$work/restored-$stamp"`,
		},
	}
	for file, wants := range cases {
		script := readFile(t, file)
		for _, want := range wants {
			if !strings.Contains(script, want) {
				t.Errorf("%s is missing %q", file, want)
			}
		}
	}
}
