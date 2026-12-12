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
		"internal/certrepo/benchmark_test.go",
		"internal/certrepo/validation_benchmark_test.go",
		"internal/renewal/benchmark_test.go",
		"internal/renewal/storm_benchmark_test.go",
		"internal/drill/benchmark_test.go",
		"internal/drill/storm_benchmark_test.go",
		"internal/drill/iter_benchmark_test.go",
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
