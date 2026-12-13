package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP51RecentIterationChangelogCoverage keeps the last three landed
// iterations (p48 human-facing lifecycle telemetry, p49 telemetry docs and
// agent benchmarks, p50 telemetry wiring contract plus dashboard alert fix)
// recorded in CHANGELOG.md with a working acceptance link. Each entry must
// carry its branch label, the section that matches its nature (Added for new
// docs and benchmarks, Fixed for the alert value-domain bug), and a link to an
// acceptance report that exists on disk.
func TestP51RecentIterationChangelogCoverage(t *testing.T) {
	changelog := readFile(t, "CHANGELOG.md")
	unreleased := sectionBetween(t, changelog, "## [Unreleased]", "## [v")

	type iteration struct {
		branch     string
		section    string
		acceptance string
		wants      []string
	}
	iterations := []iteration{
		{
			branch:     "p48-next",
			section:    "### Added",
			acceptance: "docs/acceptance/p48-next-agent-telemetry.md",
			wants: []string{
				"certwarden_agents_total",
				"certwarden_agent_last_seen_seconds",
				"TestAgentTelemetryFollowsRevocation",
			},
		},
		{
			branch:     "p49-telemetry-docs",
			section:    "### Added",
			acceptance: "docs/acceptance/p49-telemetry-docs.md",
			wants: []string{
				"internal/telemetry/catalog.go",
				"docs/TELEMETRY.md",
				"docs/DASHBOARD.md",
				"BenchmarkAgentLifecycleProjection",
				"BenchmarkAgentLifecycleExposition",
			},
		},
		{
			branch:     "p50-telemetry-wiring",
			section:    "### Added",
			acceptance: "docs/acceptance/p50-telemetry-wiring.md",
			wants: []string{
				"p50_telemetry_impl_contract_test.go",
				"Wired",
			},
		},
		{
			branch:     "p50-telemetry-wiring",
			section:    "### Fixed",
			acceptance: "docs/acceptance/p51-release-iter.md",
			wants: []string{
				"CertwardenDashboardPublishFailed",
				"TestDashboardPublishResultValuesMatchEmitter",
			},
		},
	}

	for _, it := range iterations {
		body := sectionBetween(t, unreleased, it.section, "### ")
		if body == "" {
			t.Errorf("CHANGELOG [Unreleased] has no %s section", it.section)
			continue
		}
		// split on bullet boundaries so one entry cannot satisfy another's
		// assertions or link.
		var entry string
		for _, bullet := range strings.Split(body, "\n- ") {
			if strings.Contains(bullet, "（"+it.branch+"）") {
				entry = bullet
				break
			}
		}
		if entry == "" {
			t.Errorf("CHANGELOG %s is missing an entry labelled （%s）", it.section, it.branch)
			continue
		}
		for _, want := range it.wants {
			if !strings.Contains(entry, want) {
				t.Errorf("CHANGELOG %s （%s） entry is missing %q", it.section, it.branch, want)
			}
		}
		if !strings.Contains(entry, "("+it.acceptance+")") {
			t.Errorf("CHANGELOG %s （%s） entry does not link %s", it.section, it.branch, it.acceptance)
		}
		if _, err := os.Stat(filepath.Join(repoRoot, it.acceptance)); err != nil {
			t.Errorf("acceptance report %s: %v", it.acceptance, err)
		}
	}
}

// TestP51ReleaseRegressionChangelogEntry records the release regression itself
// so the sweep that proves the p50 wiring is discoverable from the changelog.
func TestP51ReleaseRegressionChangelogEntry(t *testing.T) {
	unreleased := sectionBetween(t, readFile(t, "CHANGELOG.md"), "## [Unreleased]", "## [v")
	changed := sectionBetween(t, unreleased, "### Changed", "### ")
	if !strings.Contains(changed, "（p51-release-iter）") {
		t.Fatal("CHANGELOG [Unreleased] Changed has no （p51-release-iter） entry")
	}
	for _, want := range []string{
		"go build ./...",
		"go vet ./...",
		"go test ./... -count=1",
		"p51-release-iter.md",
	} {
		if !strings.Contains(changed, want) {
			t.Errorf("CHANGELOG p51-release-iter entry is missing %q", want)
		}
	}
}

// TestP51AcceptanceReportExists requires the release regression acceptance
// report to state its baseline, the gate results, and the dashboard enum check.
func TestP51AcceptanceReportExists(t *testing.T) {
	doc := readFile(t, "docs/acceptance/p51-release-iter.md")
	for _, want := range []string{
		"663e117",
		"go build ./...",
		"go vet ./...",
		"go test ./... -count=1",
		"make docs-consistency",
		"TestDashboardPublishResultValuesMatchEmitter",
		"TestP50TelemetryWiringMatchesCatalog",
		"result=\"error\"",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/acceptance/p51-release-iter.md is missing %q", want)
		}
	}
}

// sectionBetween returns text strictly between start and the first following
// line that begins with end (empty end means to EOF). It returns "" when start
// is absent.
func sectionBetween(t *testing.T, text, start, end string) string {
	t.Helper()
	idx := strings.Index(text, start)
	if idx < 0 {
		return ""
	}
	rest := text[idx+len(start):]
	if end == "" {
		return rest
	}
	if next := strings.Index(rest, "\n"+end); next >= 0 {
		return rest[:next]
	}
	return rest
}
