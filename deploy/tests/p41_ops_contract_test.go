package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP41ScheduledLifecycleDrill locks the regularization of the installed
// lifecycle drill: a bounded-history wrapper, a weekly timer, installer
// wiring, and an operator-facing env template must move together.
func TestP41ScheduledLifecycleDrill(t *testing.T) {
	const scriptPath = "deploy/scripts/certwarden-drill.sh"
	script := readFile(t, scriptPath)
	for _, want := range []string{
		"DRILL_ROOT",
		"REPORT_DIR",
		"RETENTION_RUNS",
		"WARDEN_SERVER_BIN",
		"flock -n 9",
		"--work-dir \"$run_dir\"",
		"--domain \"$DRILL_DOMAIN\"",
		"--json",
		`grep -q '"ok": true' "$report"`,
		"prune \"$RETENTION_RUNS\"",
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

	service := readFile(t, "deploy/systemd/certwarden-drill.service")
	for _, want := range []string{
		"EnvironmentFile=/etc/certwarden/drill.env",
		"ExecStart=/usr/local/sbin/certwarden-drill.sh",
		"ProtectSystem=full",
		"ReadWritePaths=/var/lib/certwarden-drill /run/lock",
	} {
		if !strings.Contains(service, want) {
			t.Errorf("certwarden-drill.service is missing %q", want)
		}
	}
	timer := readFile(t, "deploy/systemd/certwarden-drill.timer")
	for _, want := range []string{"OnCalendar=Sun", "Persistent=true", "Unit=certwarden-drill.service", "WantedBy=timers.target"} {
		if !strings.Contains(timer, want) {
			t.Errorf("certwarden-drill.timer is missing %q", want)
		}
	}

	installer := readFile(t, "deploy/install.sh")
	for _, want := range []string{
		"certwarden-drill.sh",
		"certwarden-drill.service",
		"certwarden-drill.timer",
		"drill.env",
		"RETENTION_RUNS=8",
	} {
		if !strings.Contains(installer, want) {
			t.Errorf("deploy/install.sh is missing %q", want)
		}
	}

	if _, err := os.Stat(filepath.Join(repoRoot, "deploy/examples/drill.env.example")); err != nil {
		t.Errorf("drill env template: %v", err)
	}
	docs := readFile(t, "docs/drill.md")
	for _, want := range []string{"certwarden-drill.timer", "RETENTION_RUNS", "DRILL_ROOT", "定期"} {
		if !strings.Contains(docs, want) {
			t.Errorf("docs/drill.md is missing %q", want)
		}
	}
}
