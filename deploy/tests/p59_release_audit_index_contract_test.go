package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP59EveryAcceptanceReportIndexedInChangelog catches a release merge race:
// p58-par-release-status landed on top of p58-audit-retention with an older
// CHANGELOG snapshot and silently dropped the audit retention entry, leaving
// main red in TestP58AuditRetentionContract. Every acceptance report must stay
// discoverable from the user-facing changelog.
func TestP59EveryAcceptanceReportIndexedInChangelog(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(repoRoot, "docs/acceptance/*.md"))
	if err != nil {
		t.Fatalf("glob acceptance reports: %v", err)
	}
	if len(paths) < 32 {
		t.Fatalf("found only %d acceptance reports, want at least 32", len(paths))
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, path := range paths {
		name := filepath.Base(path)
		if !strings.Contains(changelog, name) {
			t.Errorf("CHANGELOG.md does not reference acceptance report %s", name)
		}
	}

	// The p58 audit retention entry was the one lost in the merge; keep its
	// operator-visible facts and report link explicit so a future overwrite is
	// obvious rather than silently accepted.
	for _, want := range []string{
		"p58-audit-retention",
		"docs/acceptance/p58-audit-retention.md",
		"audit export --out FILE",
		"audit prune --older-than",
		"dry-run",
		"--apply",
		"SHA-256",
		"p59-par-release-audit",
		"docs/acceptance/p59-par-release-audit.md",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}
}

// TestP59ReleaseDocsCoverAuditRetention keeps the p58 audit archive/prune
// surface present in the release-facing docs and removes the remaining
// dashboard-publishing stale wording from the release checklist.
func TestP59ReleaseDocsCoverAuditRetention(t *testing.T) {
	notes := readFile(t, "docs/RELEASE-NOTES-GA.md")
	for _, want := range []string{
		"[`acceptance/p58-audit-retention.md`](acceptance/p58-audit-retention.md)",
		"p58 的管理审计 JSONL 归档导出与 dry-run 保留清理",
		"`audit export --out FILE` 导出 JSON Lines 归档",
		"`audit prune --older-than` 干跑保留清理",
		"| p58 | 管理审计",
		"**审计归档**",
		"未加密、未签名的 JSON Lines 明文",
		"p48–p58 的遥测、容量、跨平台、RFC 2136 DNS-01、审计归档保留与",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("docs/RELEASE-NOTES-GA.md is missing %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "docs/acceptance/p58-audit-retention.md")); err != nil {
		t.Errorf("p58 audit acceptance report: %v", err)
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"docs/acceptance/p58-audit-retention.md",
		"`audit export` JSONL/0600/原子替换/SHA-256",
		"`audit prune` 干跑与 `--apply` 边界",
		"dashboard 发布、ACME 订单/续期调度与全部遥测",
		"如导出管理审计归档",
		"清理前已确认 `audit prune --older-than` 干跑与 `--apply` 范围",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}
	for _, stale := range []string{
		"已知限制（dashboard 发布、真实公网 ACME/DNS staging 验收）",
		"dashboard 发布与真实公网 ACME/DNS 的 staging 验收状态已注明",
	} {
		if strings.Contains(checklist, stale) {
			t.Errorf("RELEASE-CHECKLIST.md still contains stale known-limits wording %q", stale)
		}
	}

	deploy := readFile(t, "docs/DEPLOY.md")
	for _, want := range []string{
		"### 6.4 日志与审计",
		"warden-server audit export --out /var/backups/certwarden/audit.jsonl --json",
		"warden-server audit prune --older-than 90d --json",
		"归档为未加密、未签名的明文",
		"等于截止时间的记录保留",
	} {
		if !strings.Contains(deploy, want) {
			t.Errorf("docs/DEPLOY.md is missing %q", want)
		}
	}

	readme := readFile(t, "README.md")
	for _, want := range []string{
		"warden-server audit export --out /var/backups/certwarden/audit.jsonl --json",
		"warden-server audit prune --older-than 90d --json",
		"prune 默认干跑，加 --apply 才删除",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md is missing %q", want)
		}
	}

	report := readFile(t, "docs/acceptance/p59-par-release-audit.md")
	for _, want := range []string{
		"# P59 验收：审计归档发布索引与文档对账",
		"p59-par-release-audit",
		"3944855",
		"TestP58AuditRetentionContract",
		"go build ./...",
		"go vet ./...",
		"go test ./... -count=1",
		"make docs-consistency",
		"TestP59EveryAcceptanceReportIndexedInChangelog",
		"TestP59ReleaseDocsCoverAuditRetention",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("docs/acceptance/p59-par-release-audit.md is missing %q", want)
		}
	}
}
