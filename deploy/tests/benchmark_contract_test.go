package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// This contract keeps the published benchmark numbers reproducible and honest:
// every benchmark name referenced by docs/benchmarks.md must still exist, the
// documented commands must target the real packages, and the doc must be
// linked from README. Numbers themselves are intentionally not asserted.

func TestBenchmarkDocIsLinkedAndComplete(t *testing.T) {
	doc := readFile(t, "docs/benchmarks.md")
	readme := readFile(t, "README.md")
	deploy := readFile(t, "docs/DEPLOY.md")
	makefile := readFile(t, "Makefile")

	if !strings.Contains(readme, "docs/benchmarks.md") {
		t.Error("README.md does not link to docs/benchmarks.md")
	}
	if !strings.Contains(deploy, "benchmarks.md") {
		t.Error("docs/DEPLOY.md does not link to benchmarks.md from the sizing guidance")
	}
	for _, want := range []string{
		"测试环境",
		"复现命令",
		"Store 规模基准",
		"单次续期落盘基准",
		"多证书并发续期",
		"签发吞吐与批量续期",
		"调度扫描",
		"容量建议",
		"已知偏差",
		"make bench",
		"make bench-storm",
		"make ops-drill",
		"fsync",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/benchmarks.md is missing %q", want)
		}
	}
	if !strings.Contains(makefile, "\nbench:\n") {
		t.Error("Makefile has no bench target")
	}
	if !strings.Contains(makefile, "\nbench-issue:\n") {
		t.Error("Makefile has no bench-issue target")
	}
	if !strings.Contains(makefile, "\nbench-storm:\n") {
		t.Error("Makefile has no bench-storm target")
	}
	if !strings.Contains(makefile, "\nbench-multica:\n") {
		t.Error("Makefile has no bench-multica target")
	}
	if !strings.Contains(makefile, "\nbench-alerts:\n") {
		t.Error("Makefile has no bench-alerts target")
	}
	if !strings.Contains(makefile, "BenchmarkMultiCertRotationTiers") {
		t.Error("Makefile bench-multica does not run BenchmarkMultiCertRotationTiers")
	}
	if !strings.Contains(makefile, "BenchmarkAlertLifecycleSQLite") {
		t.Error("Makefile bench-alerts does not run BenchmarkAlertLifecycleSQLite")
	}
	if !strings.Contains(doc, "BenchmarkMultiCertRotationTiers") {
		t.Error("docs/benchmarks.md does not document BenchmarkMultiCertRotationTiers")
	}
	if !strings.Contains(doc, "BenchmarkAlertLifecycleSQLite") {
		t.Error("docs/benchmarks.md does not document BenchmarkAlertLifecycleSQLite")
	}
	if !strings.Contains(doc, "100/500/1000") {
		t.Error("docs/benchmarks.md does not document the 100/500/1000 rotation tiers")
	}
	for _, pkg := range []string{"./internal/store", "./internal/certrepo", "./internal/renewal"} {
		if !strings.Contains(doc, pkg) {
			t.Errorf("docs/benchmarks.md does not document benchmark package %s", pkg)
		}
	}
}

func TestBenchmarkDocVersionMatchesVERSION(t *testing.T) {
	version := canonicalVersion(t)
	doc := readFile(t, "docs/benchmarks.md")
	if !strings.Contains(doc, version) {
		t.Fatalf("docs/benchmarks.md does not show the canonical version %s", version)
	}
	semver := regexp.MustCompile(`v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?`)
	for _, literal := range semver.FindAllString(doc, -1) {
		if literal != version {
			t.Errorf("docs/benchmarks.md contains stale version %q (VERSION is %s)", literal, version)
		}
	}
}

func TestBenchmarkDocNamesExistInSource(t *testing.T) {
	doc := readFile(t, "docs/benchmarks.md")
	namePattern := regexp.MustCompile(`\bBenchmark[A-Za-z0-9]+\b`)
	names := namePattern.FindAllString(doc, -1)
	if len(names) < 8 {
		t.Fatalf("docs/benchmarks.md references only %d benchmarks, want at least 8", len(names))
	}
	sort.Strings(names)
	names = compactStrings(names)

	var source strings.Builder
	for _, name := range []string{
		"internal/store/benchmark_test.go",
		"internal/store/alert_lifecycle_benchmark_test.go",
		"internal/store/alert_reconcile_benchmark_test.go",
		"internal/certrepo/benchmark_test.go",
		"internal/certrepo/validation_benchmark_test.go",
		"internal/renewal/benchmark_test.go",
		"internal/renewal/storm_benchmark_test.go",
		"internal/drill/benchmark_test.go",
		"internal/drill/storm_benchmark_test.go",
		"internal/drill/iter_benchmark_test.go",
		"internal/inventory/benchmark_test.go",
		"internal/telemetry/benchmark_test.go",
	} {
		source.WriteString(readFile(t, name))
		source.WriteByte('\n')
	}
	for _, name := range names {
		if !strings.Contains(source.String(), "func "+name+"(") {
			t.Errorf("docs/benchmarks.md references %s but no benchmark function defines it", name)
		}
	}
}

func TestBenchmarkDocDoesNotClaimCIRun(t *testing.T) {
	doc := readFile(t, "docs/benchmarks.md")
	ci := readFile(t, ".github/workflows/ci.yml")
	if strings.Contains(ci, "make bench") || strings.Contains(ci, "go test ./internal/store") {
		t.Error("CI now runs benchmarks; update docs/benchmarks.md noise guidance and this contract")
	}
	if !strings.Contains(doc, "不进入 CI") && !strings.Contains(doc, "not part of CI") {
		t.Error("docs/benchmarks.md does not explain that benchmarks are excluded from CI")
	}
}

// TestOpsDrillEntrypointCoversStormAndAlertChain keeps the p27 one-command
// drill wired to the p25 alert/rotation-chain SOP and the p26 rotation-storm
// benchmark. It also guards the documented quick/full profiles and the
// machine-readable report contract.
func TestOpsDrillEntrypointCoversStormAndAlertChain(t *testing.T) {
	makefile := readFile(t, "Makefile")
	script := readFile(t, "deploy/ops-drill.sh")
	runbook := readFile(t, "docs/RUNBOOK.md")
	benchmarks := readFile(t, "docs/benchmarks.md")

	for _, want := range []string{"\nops-drill:\n", "OPS_DRILL_PROFILE", "deploy/ops-drill.sh"} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile does not expose %q", want)
		}
	}
	for _, want := range []string{
		"OPS_DRILL_PROFILE",
		"BenchmarkRotationStorm",
		"deploy/rotation-drill.sh",
		"alert-scenarios.sh",
		"drill.result",
		"ops-drill.json",
		"--skip-alert",
		"--skip-rotation",
		"--skip-bench",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy/ops-drill.sh is missing %q", want)
		}
	}
	for _, want := range []string{"演练 SOP", "make ops-drill", "dist/ops-drill-<UTC>"} {
		if !strings.Contains(runbook, want) {
			t.Errorf("docs/RUNBOOK.md is missing %q", want)
		}
	}
	if !strings.Contains(benchmarks, "make ops-drill") {
		t.Error("docs/benchmarks.md does not link the ops drill smoke")
	}

	info, err := os.Stat(filepath.Join(repoRoot, "deploy/ops-drill.sh"))
	if err != nil {
		t.Fatalf("stat deploy/ops-drill.sh: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Error("deploy/ops-drill.sh is not executable")
	}
}

func compactStrings(in []string) []string {
	out := in[:0]
	for _, s := range in {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

// Guard against accidentally committing a benchmark output file as a fixture.
func TestBenchmarkOutputsAreNotCommitted(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join(repoRoot, "docs"))
	if err != nil {
		t.Fatalf("read docs: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "bench-") || strings.HasSuffix(entry.Name(), ".bench") {
			t.Errorf("unexpected benchmark artifact in docs/: %s", entry.Name())
		}
	}
}
