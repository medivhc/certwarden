package tests

import (
	"strings"
	"testing"
)

// TestRunbookMatchesAlertTestScenarioTable keeps the on-call scenario table in
// docs/RUNBOOK.md aligned with the actual `alert-test --scenarios` presets.
// The `expiry` preset was previously missing from the table even though the
// CLI listed it.
func TestRunbookMatchesAlertTestScenarioTable(t *testing.T) {
	runbook := readFile(t, "docs/RUNBOOK.md")
	scenarios := readFile(t, "cmd/warden-server/alert_scenarios.go")
	cli := readFile(t, "docs/CLI.md")

	for _, name := range []string{"renewal", "expiry", "ca-disconnect", "disk-full", "clock-skew", "renewal-storm"} {
		if !strings.Contains(scenarios, `"`+name+`"`) {
			t.Errorf("alert_scenarios.go no longer defines %q", name)
		}
		if !strings.Contains(runbook, name) {
			t.Errorf("docs/RUNBOOK.md does not document scenario %q", name)
		}
		if !strings.Contains(cli, name) {
			t.Errorf("docs/CLI.md does not document scenario %q", name)
		}
	}
	if !strings.Contains(runbook, "告警/轮换链路") {
		t.Error("docs/RUNBOOK.md section 6 no longer mentions the alert/rotation chain scenario")
	}
	if !strings.Contains(runbook, "certificate.expiring") {
		t.Error("docs/RUNBOOK.md scenario table is missing the expiry payload type")
	}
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
