package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestP60ReleaseDocsIndexAdminControlPlane keeps the p59 admin control plane
// visible in the release-facing index after p59-admin-control-plane landed in
// main without updating RELEASE-NOTES-GA.md or RELEASE-CHECKLIST.md. The CHANGELOG
// entry already exists; the gap is that release notes and checklist stopped at
// p58 and did not mention providers/domains/backup/verify.
func TestP60ReleaseDocsIndexAdminControlPlane(t *testing.T) {
	notes := readFile(t, "docs/RELEASE-NOTES-GA.md")
	for _, want := range []string{
		"[`acceptance/p59-admin-control-plane.md`](acceptance/p59-admin-control-plane.md)",
		"p59 的管理面控制平面四端点",
		"providers/domains/backup/verify",
		"admin socket",
		"| p59 | 管理面控制平面",
		"**管理面控制平面**",
		"仅通过本地 admin Unix socket 访问",
		"p48–p59 的遥测、容量、跨平台、RFC 2136 DNS-01、审计归档保留、",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("docs/RELEASE-NOTES-GA.md is missing %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "docs/acceptance/p59-admin-control-plane.md")); err != nil {
		t.Errorf("p59 admin acceptance report: %v", err)
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"docs/acceptance/p59-admin-control-plane.md",
		"provider/domain upsert、AES-GCM 凭据",
		"在线备份、数据校验、`backup_dir`",
		"启动注册与 OpenAPI/契约测试",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p59-admin-control-plane",
		"docs/acceptance/p59-admin-control-plane.md",
		"provider.upsert",
		"domain.upsert",
		"backup.create",
		"verify.run",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	report := readFile(t, "docs/acceptance/p60-par-release-index.md")
	for _, want := range []string{
		"# P60 验收：管理面控制平面发布索引对账",
		"p60-par-release-index",
		"cd62c74",
		"TestP59AdminControlPlaneContract",
		"TestP60ReleaseDocsIndexAdminControlPlane",
		"go build ./...",
		"go vet ./...",
		"go test ./... -count=1",
		"make docs-consistency",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("docs/acceptance/p60-par-release-index.md is missing %q", want)
		}
	}
}
