package tests

import (
	"strings"
	"testing"
)

// TestRotationDrillSupportsMultiCAAndDryRun keeps the deploy script's promised
// interface in sync with its implementation. The dry-run mode is the safety
// property under test: it must run the full pipeline while writing only to
// throwaway directories.
func TestRotationDrillSupportsMultiCAAndDryRun(t *testing.T) {
	script := readFile(t, "deploy/rotation-drill.sh")
	for _, want := range []string{
		"--ca-pool",
		"--fail-ca-round",
		"--dry-run",
		"ca_pool_size",
		"ca_rotations",
		"ca_fallbacks",
		`report_dir="$work/report"`,
		`work="$work_root/run-$stamp"`,
		`rm -rf "$work_root"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy/rotation-drill.sh is missing %q", want)
		}
	}

	// A dry run must never fall through to the persistent default report dir.
	if !strings.Contains(script, `dry-run: ignoring --report-dir`) {
		t.Error("dry-run does not warn when --report-dir is ignored")
	}
	if !strings.Contains(script, `printf 'rotation-drill: dry-run artifacts discarded\n'`) {
		t.Error("dry-run cleanup does not discard artifacts")
	}
}

func TestDrillDocsDescribeMultiCAAndDryRun(t *testing.T) {
	docs := readFile(t, "docs/drill.md")
	for _, want := range []string{"--ca-pool", "--fail-ca-round", "--dry-run", "ca_rotations", "ca_fallbacks", "run-<UTC>", "幂等"} {
		if !strings.Contains(docs, want) {
			t.Errorf("docs/drill.md is missing %q", want)
		}
	}
}
