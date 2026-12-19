package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/telemetry"
)

// TestP58ReleaseDocsReflectWiredSubsystems removes the remaining stale status
// phrases from operator/release docs and ties the corrected wording to the
// production call sites that made dashboard publishing, orders and DNS
// telemetry real. p41/p42 wired the dashboard and p56 closed the last reserved
// telemetry families, but several docs still told operators those paths were
// pending.
func TestP58ReleaseDocsReflectWiredSubsystems(t *testing.T) {
	stale := map[string][]string{
		"README.md": {
			"静态页发布到 nexus 锚点的能力待接线",
		},
		"docs/DEPLOY.md": {
			"dashboard 发布等其余子系统仍按各自状态标记",
			"dashboard 发布等其余业务指标仍随对应子系统接线生效",
		},
		"docs/MONITORING.md": {
			"订单、DNS 等指标尚未全部由生产调度器产生",
		},
		"docs/RELEASE.md": {
			"dashboard 发布与真实公网 DNS 验收待完成",
		},
	}
	for file, phrases := range stale {
		doc := readFile(t, file)
		for _, phrase := range phrases {
			if strings.Contains(doc, phrase) {
				t.Errorf("%s still contains stale status %q", file, phrase)
			}
		}
	}

	positive := map[string][]string{
		"README.md": {
			"`dashboard` 静态页生成/周期发布已接通",
			"/metrics",
			"Prometheus/Alertmanager",
		},
		"docs/DEPLOY.md": {
			"dashboard 静态页发布、告警生命周期与 telemetry 投影均已接线",
			"catalog 中全部指标 family 均已接线",
		},
		"docs/MONITORING.md": {
			"全部 telemetry family 均已接线",
			"TELEMETRY.md",
		},
		"docs/RELEASE.md": {
			"dashboard 发布、ACME 调度与全部遥测 family 均已接线",
		},
	}
	for file, wants := range positive {
		doc := readFile(t, file)
		for _, want := range wants {
			if !strings.Contains(doc, want) {
				t.Errorf("%s is missing corrected status %q", file, want)
			}
		}
	}

	for _, family := range telemetry.Catalog() {
		if !family.Wired {
			t.Errorf("telemetry catalog family %s is still reserved", family.Name)
		}
	}
	for _, evidence := range []struct {
		file string
		call string
	}{
		{"internal/dashboard/runner.go", "ObserveDashboardPublish("},
		{"internal/orders/orders.go", "ObserveOrder("},
		{"internal/acme/challenge.go", "ObserveDNS("},
		{"internal/api/routes.go", "DistributionMiddleware("},
	} {
		if !strings.Contains(readFile(t, evidence.file), evidence.call) {
			t.Errorf("%s no longer contains production call %q; docs status may be stale again", evidence.file, evidence.call)
		}
	}
}

// TestP58ReleaseNotesAndChangelogCoverRecentIterations keeps the release-facing
// index complete after p51: p52–p57 landed with acceptance reports, but the GA
// release notes stopped at p51, the checklist stopped at p51, and three
// CHANGELOG entries (p52-contract, p56-ops-iter, p57-rfc2136-dns) were lost in
// merges even though their reports listed CHANGELOG.md as changed.
func TestP58ReleaseNotesAndChangelogCoverRecentIterations(t *testing.T) {
	recent := []struct {
		branch     string
		acceptance string
	}{
		{"p52-contract", "docs/acceptance/p52-contract.md"},
		{"p52-ops-iter", "docs/acceptance/p52-ops-iter.md"},
		{"p53-bench-iter", "docs/acceptance/p53-bench-iter.md"},
		{"p54-ops-iter", "docs/acceptance/p54-ops-iter.md"},
		{"p55-ops-capacity", "docs/acceptance/p55-ops-capacity.md"},
		{"p56-ops-iter", "docs/acceptance/p56-reserved-metrics.md"},
		{"p56-xplat-matrix", "docs/acceptance/p56-xplat-matrix.md"},
		{"p57-rfc2136-dns", "docs/acceptance/p57-rfc2136-dns.md"},
		{"p57-par-audit-emit", "docs/acceptance/p57-par-audit-emit.md"},
		{"cw-next-sec", "docs/acceptance/cw-next-sec.md"},
		{"p58-par-release-status", "docs/acceptance/p58-par-release-status.md"},
	}

	notes := readFile(t, "docs/RELEASE-NOTES-GA.md")
	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	unreleased := sectionBetween(t, readFile(t, "CHANGELOG.md"), "## [Unreleased]", "## [v")

	for _, it := range recent {
		if _, err := os.Stat(filepath.Join(repoRoot, it.acceptance)); err != nil {
			t.Errorf("acceptance report %s: %v", it.acceptance, err)
		}
		relLink := strings.TrimPrefix(it.acceptance, "docs/")
		if !strings.Contains(notes, "]("+relLink+")") {
			t.Errorf("docs/RELEASE-NOTES-GA.md does not link %s", it.acceptance)
		}
		if !strings.Contains(checklist, it.acceptance) {
			t.Errorf("RELEASE-CHECKLIST.md does not list %s", it.acceptance)
		}
		if !strings.Contains(unreleased, "（"+it.branch+"）") {
			t.Errorf("CHANGELOG [Unreleased] has no （%s） entry", it.branch)
		}
		if !strings.Contains(unreleased, "("+it.acceptance+")") {
			t.Errorf("CHANGELOG （%s） entry does not link %s", it.branch, it.acceptance)
		}
	}

	// Every acceptance link in the release notes must resolve on disk so the
	// upgrade-facing index cannot rot into dead links.
	linkPattern := regexp.MustCompile(`\]\((acceptance/[^)#]+)\)`)
	matches := linkPattern.FindAllStringSubmatch(notes, -1)
	if len(matches) < 25 {
		t.Fatalf("docs/RELEASE-NOTES-GA.md has only %d acceptance links, want at least 25", len(matches))
	}
	seen := map[string]bool{}
	for _, match := range matches {
		rel := match[1]
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if _, err := os.Stat(filepath.Join(repoRoot, "docs", rel)); err != nil {
			t.Errorf("docs/RELEASE-NOTES-GA.md links missing report %s: %v", rel, err)
		}
	}

	for _, row := range []string{
		"| p52 |", "| p53 |", "| p54 |", "| p55 |", "| p56 |", "| p57 |", "| p58 |",
	} {
		if !strings.Contains(notes, row) {
			t.Errorf("docs/RELEASE-NOTES-GA.md change summary is missing row %q", row)
		}
	}
	for _, want := range []string{
		"变更摘要（p29–p37 及后续至 p58）",
		"（含 p29–p58）",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("docs/RELEASE-NOTES-GA.md is missing %q", want)
		}
	}

	report := readFile(t, "docs/acceptance/p58-par-release-status.md")
	for _, want := range []string{
		"# P58 验收：发布与运维文档状态对账",
		"p58-par-release-status",
		"42bcaf3",
		"go build ./...",
		"go vet ./...",
		"go test ./... -count=1",
		"make docs-consistency",
		"TestP58ReleaseDocsReflectWiredSubsystems",
		"TestP58ReleaseNotesAndChangelogCoverRecentIterations",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("docs/acceptance/p58-par-release-status.md is missing %q", want)
		}
	}
}
