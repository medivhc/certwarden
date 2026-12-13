package tests

import (
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/telemetry"
)

// TestP49TelemetryCatalogCoverage keeps docs/TELEMETRY.md in lockstep with the
// production metric catalog. Every family must appear in the table with its
// type, and the wired column must match the catalog's Wired flag, so a metric
// cannot be documented as production while the serve path never emits it (or
// vice versa).
func TestP49TelemetryCatalogCoverage(t *testing.T) {
	doc := readFile(t, "docs/TELEMETRY.md")

	for _, family := range telemetry.Catalog() {
		row := tableRow(t, doc, "| `"+family.Name+"` |")
		if row == "" {
			t.Errorf("docs/TELEMETRY.md has no table row for %s", family.Name)
			continue
		}
		if !strings.Contains(row, "| "+family.Type+" |") {
			t.Errorf("docs/TELEMETRY.md row for %s does not declare type %q", family.Name, family.Type)
		}
		status := "⏳ 预留"
		if family.Wired {
			status = "✅ 生产"
		}
		if !strings.Contains(row, status) {
			t.Errorf("docs/TELEMETRY.md row for %s should be %q", family.Name, status)
		}
	}
}

// TestP49TelemetryDocsLinks keeps the operator entry points discoverable and
// makes sure the dashboard reference documents the publish surface operators
// actually use.
func TestP49TelemetryDocsLinks(t *testing.T) {
	readme := readFile(t, "README.md")
	for _, want := range []string{
		"docs/TELEMETRY.md",
		"docs/DASHBOARD.md",
		"agent 遥测基准",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md is missing %q", want)
		}
	}

	telemetryDoc := readFile(t, "docs/TELEMETRY.md")
	for _, want := range []string{
		"(MONITORING.md)",
		"(DASHBOARD.md)",
		"(benchmarks.md)",
		"internal/telemetry/catalog.go",
		"make bench-agent-lifecycle",
		"certwarden_agents_total",
		"certwarden_agent_last_seen_seconds",
		"CertwardenAgentStale",
		"整族替换",
	} {
		if !strings.Contains(telemetryDoc, want) {
			t.Errorf("docs/TELEMETRY.md is missing %q", want)
		}
	}

	dashboard := readFile(t, "docs/DASHBOARD.md")
	for _, want := range []string{
		"status.json",
		"refresh_interval",
		"POST /v1/admin/dashboard/publish",
		"certwarden_dashboard_certificates_total",
		"certwarden_certificate_expiry_seconds",
		"certwarden_agents_total",
		"certwarden_agent_last_seen_seconds",
		"nexus-page-dir",
	} {
		if !strings.Contains(dashboard, want) {
			t.Errorf("docs/DASHBOARD.md is missing %q", want)
		}
	}
}

// TestP49AgentBenchmarkContract locks the benchmark entry points referenced by
// docs/TELEMETRY.md and docs/benchmarks.md. The benchmarks themselves run via
// `make bench-agent-lifecycle`; this test only prevents the harness from being
// renamed or dropped without updating the docs and acceptance record.
func TestP49AgentBenchmarkContract(t *testing.T) {
	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"bench-agent-lifecycle:",
		"BENCH_AGENT_TIME ?= 50x",
		"BenchmarkAgentLifecycleProjection",
		"BenchmarkAgentLifecycleExposition",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	inventoryBench := readFile(t, "internal/inventory/benchmark_test.go")
	if !strings.Contains(inventoryBench, "func BenchmarkAgentLifecycleProjection") {
		t.Error("internal/inventory/benchmark_test.go is missing BenchmarkAgentLifecycleProjection")
	}
	telemetryBench := readFile(t, "internal/telemetry/benchmark_test.go")
	if !strings.Contains(telemetryBench, "func BenchmarkAgentLifecycleExposition") {
		t.Error("internal/telemetry/benchmark_test.go is missing BenchmarkAgentLifecycleExposition")
	}

	benchmarks := readFile(t, "docs/benchmarks.md")
	for _, want := range []string{
		"agent 生命周期遥测基准",
		"BenchmarkAgentLifecycleProjection",
		"BenchmarkAgentLifecycleExposition",
		"make bench-agent-lifecycle",
	} {
		if !strings.Contains(benchmarks, want) {
			t.Errorf("docs/benchmarks.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p49-telemetry-docs",
		"docs/TELEMETRY.md",
		"docs/DASHBOARD.md",
		"docs/acceptance/p49-telemetry-docs.md",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}
}

// tableRow returns the single line starting with prefix, or "" when absent.
func tableRow(t *testing.T, doc, prefix string) string {
	t.Helper()
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}
