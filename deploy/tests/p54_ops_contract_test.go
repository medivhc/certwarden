package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP54AlertLifecycleCLI covers the process-restart boundary of the durable
// alert lifecycle: the regression test must exist and drive the operator CLI
// through ack -> silence -> resolve, not only the in-process Lifecycle API.
func TestP54AlertLifecycleCLI(t *testing.T) {
	const path = "cmd/warden-server/alerts_lifecycle_regression_test.go"
	source := readFile(t, path)
	for _, want := range []string{
		"func TestAlertsLifecycleSurvivesReopen",
		`"ack"`,
		`"silence"`,
		`"silences"`,
		`"resolve"`,
		`"list"`,
		"--status",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("%s is missing %q", path, want)
		}
	}
}

// TestP54ScheduledOpsDrill locks the opt-in monthly alert/rotation drill:
// wrapper script, systemd units, installer wiring, env template, and the
// operator docs must move together. The wrapper reuses deploy/ops-drill.sh, so
// this test also pins the flags it forwards.
func TestP54ScheduledOpsDrill(t *testing.T) {
	const scriptPath = "deploy/scripts/certwarden-ops-drill.sh"
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"REPO_DIR",
		"REPORT_DIR",
		"RETENTION_RUNS",
		"PROFILE",
		"SKIP_BENCH",
		"WARDEN_SERVER_BIN",
		"flock -n 9",
		"deploy/ops-drill.sh",
		`--profile "$PROFILE"`,
		`--report-dir "$run_dir"`,
		"--skip-bench",
		`grep -q '"ok": true' "$report"`,
		`ln -sfn "$run_dir" "$REPORT_DIR/latest"`,
		`prune "$RETENTION_RUNS"`,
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

	service := readFile(t, "deploy/systemd/certwarden-ops-drill.service")
	for _, want := range []string{
		"EnvironmentFile=/etc/certwarden/ops-drill.env",
		"ExecStart=/usr/local/sbin/certwarden-ops-drill.sh",
		"ConditionPathExists=/etc/certwarden/ops-drill.env",
		"ProtectSystem=full",
		"ProtectHome=true",
		"NoNewPrivileges=true",
		"ReadWritePaths=/var/lib/certwarden-ops-drill /run/lock",
	} {
		if !strings.Contains(service, want) {
			t.Errorf("deploy/systemd/certwarden-ops-drill.service is missing %q", want)
		}
	}

	timer := readFile(t, "deploy/systemd/certwarden-ops-drill.timer")
	for _, want := range []string{
		"OnCalendar=*-*-01",
		"Persistent=true",
		"Unit=certwarden-ops-drill.service",
		"WantedBy=timers.target",
	} {
		if !strings.Contains(timer, want) {
			t.Errorf("deploy/systemd/certwarden-ops-drill.timer is missing %q", want)
		}
	}

	env := readFile(t, "deploy/examples/ops-drill.env.example")
	for _, want := range []string{
		"REPO_DIR=",
		"REPORT_DIR=",
		"RETENTION_RUNS=8",
		"PROFILE=quick",
		"SKIP_BENCH=1",
		"WARDEN_SERVER_BIN=",
		"LOCK_FILE=",
	} {
		if !strings.Contains(env, want) {
			t.Errorf("deploy/examples/ops-drill.env.example is missing %q", want)
		}
	}

	install := readFile(t, "deploy/install.sh")
	for _, want := range []string{
		"--with-ops-drill-timer)",
		"opt_ops_drill_timer=1",
		`ops_drill_env="$config_dir/ops-drill.env"`,
		`install_file "$repo_dir/deploy/scripts/certwarden-ops-drill.sh"`,
		"install_unit certwarden-ops-drill.service",
		"install_unit certwarden-ops-drill.timer",
		"units+=(certwarden-ops-drill.timer)",
	} {
		if !strings.Contains(install, want) {
			t.Errorf("deploy/install.sh is missing %q", want)
		}
	}

	// The timer is opt-in, so the default install path must not mention the
	// units outside the guarded blocks.
	if strings.Count(install, "install_unit certwarden-ops-drill.service") != 1 {
		t.Error("certwarden-ops-drill.service must only be installed behind --with-ops-drill-timer")
	}

	runbook := readFile(t, "docs/RUNBOOK.md")
	for _, want := range []string{
		"### 3.3 每月告警/轮换演练（`certwarden-ops-drill.timer`）",
		"--with-ops-drill-timer",
		"certwarden-ops-drill.timer",
		"ops-drill.env",
		"REPORT_DIR/latest",
		"make ops-regression",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/RUNBOOK.md is missing %q", want)
		}
	}

	drill := readFile(t, "docs/drill.md")
	for _, want := range []string{
		"### 10.2 每月告警/轮换演练",
		"certwarden-ops-drill.timer",
		"certwarden-ops-drill.sh",
		"SKIP_BENCH",
		"PROFILE",
	} {
		if !strings.Contains(drill, want) {
			t.Errorf("docs/drill.md is missing %q", want)
		}
	}

	makefile := readFile(t, "Makefile")
	if !strings.Contains(makefile, "ops-regression:") {
		t.Error("Makefile is missing the ops-regression target referenced by the timer docs")
	}
}
