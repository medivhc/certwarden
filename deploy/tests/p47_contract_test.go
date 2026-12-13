package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP47ContractSnapshotAndCronDrill keeps the p47 anti-drift snapshot and the
// cron wrapper wired together. The snapshot test lives in internal/api; this
// test proves the checked-in artifact, update entry point, installer wiring and
// operator documentation cannot silently disappear.
func TestP47ContractSnapshotAndCronDrill(t *testing.T) {
	snapshotTest := readFile(t, "internal/api/openapi_snapshot_test.go")
	for _, want := range []string{
		"TestOpenAPIContractSnapshot",
		`openAPISnapshotPath = "testdata/openapi.snapshot.json"`,
		`flag.Bool("update"`,
		"sha256",
		`"document"`,
	} {
		if !strings.Contains(snapshotTest, want) {
			t.Errorf("internal/api/openapi_snapshot_test.go is missing %q", want)
		}
	}

	snapshotPath := filepath.Join(repoRoot, "internal/api/testdata/openapi.snapshot.json")
	if _, err := os.Stat(snapshotPath); err != nil {
		t.Fatalf("missing OpenAPI snapshot %s: %v", snapshotPath, err)
	}
	snapshot := readFile(t, "internal/api/testdata/openapi.snapshot.json")
	for _, want := range []string{
		`"sha256":`,
		`"openapi": "3.1.0"`,
		`"paths":`,
		`"components":`,
	} {
		if !strings.Contains(snapshot, want) {
			t.Errorf("openapi.snapshot.json is missing %q", want)
		}
	}

	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"openapi-snapshot-update:",
		"TestOpenAPIContractSnapshot",
		"backup-corruption-drill-cron:",
		"deploy/scripts/certwarden-backup-corruption-drill.sh",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	const wrapperPath = "deploy/scripts/certwarden-backup-corruption-drill.sh"
	wrapper := readFile(t, wrapperPath)
	for _, want := range []string{
		"DRILL_ROOT",
		"REPORT_DIR",
		"RETENTION_RUNS",
		"DRILL_TIMEOUT",
		"MAX_BYTES",
		"flock -n 9",
		"timeout --signal=TERM --kill-after=30",
		`'"ok"[[:space:]]*:[[:space:]]*true'`,
		"prune \"$RETENTION_RUNS\"",
		"drill.err",
	} {
		if !strings.Contains(wrapper, want) {
			t.Errorf("%s is missing %q", wrapperPath, want)
		}
	}
	info, err := os.Stat(filepath.Join(repoRoot, wrapperPath))
	if err != nil {
		t.Fatalf("stat %s: %v", wrapperPath, err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("%s is not executable", wrapperPath)
	}

	if _, err := os.Stat(filepath.Join(repoRoot, "deploy/examples/backup-corruption.env.example")); err != nil {
		t.Errorf("backup-corruption env template: %v", err)
	}
	cron := readFile(t, "deploy/examples/cron.d/certwarden-backup-corruption")
	for _, want := range []string{
		". /etc/certwarden/backup-corruption.env",
		"/usr/local/sbin/certwarden-backup-corruption-drill.sh",
	} {
		if !strings.Contains(cron, want) {
			t.Errorf("cron example is missing %q", want)
		}
	}

	installer := readFile(t, "deploy/install.sh")
	for _, want := range []string{
		"certwarden-backup-corruption.sh",
		"certwarden-backup-corruption-drill.sh",
		"backup-corruption.env",
		"MAX_BYTES=1024",
		"RETENTION_RUNS=8",
	} {
		if !strings.Contains(installer, want) {
			t.Errorf("deploy/install.sh is missing %q", want)
		}
	}

	release := readFile(t, "deploy/release.sh")
	if !strings.Contains(release, `cp "$repo/scripts/drill-backup-corruption.sh"`) {
		t.Error("deploy/release.sh does not ship scripts/drill-backup-corruption.sh")
	}

	drill := readFile(t, "docs/drill.md")
	for _, want := range []string{
		"certwarden-backup-corruption-drill.sh",
		"backup-corruption.env",
		"DRILL_TIMEOUT",
		"make backup-corruption-drill-cron",
		"cron",
	} {
		if !strings.Contains(drill, want) {
			t.Errorf("docs/drill.md is missing %q", want)
		}
	}
	runbook := readFile(t, "docs/runbook-backup-corruption.md")
	for _, want := range []string{
		"## 3.3 定时/cron 运行",
		"certwarden-backup-corruption-drill.sh",
		"make backup-corruption-drill-cron",
	} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/runbook-backup-corruption.md is missing %q", want)
		}
	}

	notes := readFile(t, "docs/RELEASE-NOTES-GA.md")
	for _, want := range []string{
		"p47",
		"acceptance/p47-contract-snapshot.md",
		"make backup-corruption-drill-cron",
		"TestOpenAPIContractSnapshot",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("docs/RELEASE-NOTES-GA.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	unreleased := sectionBefore(changelog, "## [v1.0.0]", t)
	for _, want := range []string{
		"p47",
		"certwarden-backup-corruption-drill.sh",
		"TestOpenAPIContractSnapshot",
		"docs/acceptance/p47-contract-snapshot.md",
	} {
		if !strings.Contains(unreleased, want) {
			t.Errorf("CHANGELOG Unreleased is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"docs/acceptance/p47-contract-snapshot.md",
		"make backup-corruption-drill-cron",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	report := readFile(t, "docs/acceptance/p47-contract-snapshot.md")
	for _, want := range []string{
		"# P47 OpenAPI 契约快照与备份损坏演练常态化",
		"p47-contract-snapshot",
		"TestOpenAPIContractSnapshot",
		"internal/api/testdata/openapi.snapshot.json",
		"make openapi-snapshot-update",
		"make backup-corruption-drill-cron",
		"make docs-consistency",
		"遗留风险",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("p47 acceptance report is missing %q", want)
		}
	}
}
