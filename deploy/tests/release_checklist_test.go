package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseChecklistCoversEveryGate(t *testing.T) {
	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"# certwarden 发布前检查清单",
		"## 0. 发布决策与冻结",
		"## 1. 代码与质量门禁",
		"## 2. CLI UX 门禁",
		"## 3. 功能验收",
		"## 4. 发布产物",
		"## 5. 安装、升级与回滚演练",
		"## 6. 文档与沟通",
		"## 7. 安全与凭据",
		"## 8. 可观测性与回滚准备",
		"## 9. 发布签字",
		"make fmt-check",
		"make check",
		"make race",
		"make cli-ux-smoke",
		"make install-test",
		"make product-drill",
		"make recovery-drill",
		"make p8-acceptance",
		"make prometheus-check",
		"make release",
		"sha256sum -c SHA256SUMS",
		"MANIFEST.json",
		"install.sh install",
		"install.sh upgrade",
		"install.sh rollback",
		"warden-server verify",
		"warden-server doctor",
		"VERSION",
		"CHANGELOG.md",
		"master key",
		"回滚",
		"发布负责人",
		"复核人",
		"发布日期",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}
	if count := strings.Count(checklist, "- [ ]"); count < 40 {
		t.Errorf("RELEASE-CHECKLIST.md has only %d checkboxes; expected at least 40", count)
	}
}

func TestReleaseChecklistIsLinkedFromDocs(t *testing.T) {
	for _, file := range []string{
		"README.md",
		"docs/RELEASE.md",
		"docs/CLI.md",
	} {
		if !strings.Contains(readFile(t, file), "RELEASE-CHECKLIST.md") {
			t.Errorf("%s does not link to RELEASE-CHECKLIST.md", file)
		}
	}
}

func TestReleaseBundleShipsChecklist(t *testing.T) {
	script := readFile(t, "deploy/release.sh")
	if !strings.Contains(script, "RELEASE-CHECKLIST.md") {
		t.Error("deploy/release.sh does not copy RELEASE-CHECKLIST.md into the bundle")
	}
	release := readFile(t, "docs/RELEASE.md")
	if !strings.Contains(release, "RELEASE-CHECKLIST.md") {
		t.Error("docs/RELEASE.md does not mention the packaged checklist")
	}
}

func TestCLIUXSmokeTargetAndCIWiring(t *testing.T) {
	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"cli-ux-smoke:",
		"deploy/tests/cli-ux-smoke.sh",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	ci := readFile(t, ".github/workflows/ci.yml")
	if !strings.Contains(ci, "make cli-ux-smoke") {
		t.Error("CI does not run `make cli-ux-smoke`")
	}

	info, err := os.Stat(filepath.Join(repoRoot, "deploy/tests/cli-ux-smoke.sh"))
	if err != nil {
		t.Fatalf("stat cli-ux-smoke.sh: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Error("deploy/tests/cli-ux-smoke.sh is not executable")
	}

	script := readFile(t, "deploy/tests/cli-ux-smoke.sh")
	for _, want := range []string{
		"warden-server", "warden-agent", "did you mean", "hint:", "--quiet",
		"--no-color", "NO_COLOR", "CERTWARDEN_COLOR", "json.tool",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("cli-ux-smoke.sh is missing %q", want)
		}
	}
}

func TestCLIUXDocumentationCoversOutputContract(t *testing.T) {
	cli := readFile(t, "docs/CLI.md")
	for _, want := range []string{
		"--quiet",
		"--no-color",
		"CERTWARDEN_COLOR",
		"stdout",
		"stderr",
		"did you mean",
		"RELEASE-CHECKLIST.md",
	} {
		if !strings.Contains(cli, want) {
			t.Errorf("docs/CLI.md is missing %q", want)
		}
	}
}
