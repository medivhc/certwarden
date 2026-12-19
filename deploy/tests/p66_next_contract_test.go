package tests

import (
	"regexp"
	"strings"
	"testing"
)

// TestP66NextContract pins the opt-in dashboard domain redaction feature:
// config field, builder hashing, serve/CLI wiring, docs, and release indexes.
func TestP66NextContract(t *testing.T) {
	configSource := readFile(t, "internal/config/config.go")
	for _, want := range []string{
		"RedactDomains bool `yaml:\"redact_domains\"`",
		"type DashboardConfig struct",
	} {
		if !strings.Contains(configSource, want) {
			t.Errorf("internal/config/config.go is missing %q", want)
		}
	}

	builder := readFile(t, "internal/dashboard/dashboard.go")
	for _, want := range []string{
		"func (s *Service) SetRedactDomains(enabled bool)",
		"func RedactDomain(domain string) string",
		`"sha256:" + hex.EncodeToString(sum[:])[:16]`,
		"if s.redactDomains {",
		"row.PrimaryDomain = RedactDomain(row.PrimaryDomain)",
		"row.Names[i] = RedactDomain(row.Names[i])",
	} {
		if !strings.Contains(builder, want) {
			t.Errorf("internal/dashboard/dashboard.go is missing %q", want)
		}
	}

	serve := readFile(t, "cmd/warden-server/serve.go")
	for _, want := range []string{
		"service.SetRedactDomains(cfg.Dashboard.RedactDomains)",
		`"redact_domains", cfg.Dashboard.RedactDomains`,
	} {
		if !strings.Contains(serve, want) {
			t.Errorf("cmd/warden-server/serve.go is missing %q", want)
		}
	}

	cli := readFile(t, "cmd/warden-server/dashboard.go")
	for _, want := range []string{
		`fs.Bool("redact-domains", false`,
		"service.SetRedactDomains(*redactDomains)",
	} {
		if !strings.Contains(cli, want) {
			t.Errorf("cmd/warden-server/dashboard.go is missing %q", want)
		}
	}

	help := readFile(t, "cmd/warden-server/help.go")
	for _, want := range []string{
		"[--redact-domains]",
		"hide plaintext domains",
		"sha256:<16-hex>",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("cmd/warden-server/help.go is missing %q", want)
		}
	}

	example := readFile(t, "deploy/examples/server.yaml")
	if !strings.Contains(example, "redact_domains: false") {
		t.Error("deploy/examples/server.yaml is missing redact_domains example")
	}

	dashboardDocs := readFile(t, "docs/DASHBOARD.md")
	for _, want := range []string{
		"redact_domains: false",
		"sha256:<16 位十六进制>",
		"不加盐",
		"--redact-domains",
	} {
		if !strings.Contains(dashboardDocs, want) {
			t.Errorf("docs/DASHBOARD.md is missing %q", want)
		}
	}

	cliDocs := readFile(t, "docs/CLI.md")
	for _, want := range []string{
		"--redact-domains",
		"dashboard.redact_domains: true",
		"sha256:",
	} {
		if !strings.Contains(cliDocs, want) {
			t.Errorf("docs/CLI.md is missing %q", want)
		}
	}

	design := readFile(t, "docs/DESIGN.md")
	if strings.Contains(design, "`dashboard.redact_domains`（仅显示哈希）选项（后续）") {
		t.Error("docs/DESIGN.md still marks dashboard.redact_domains as future work")
	}
	for _, want := range []string{
		"dashboard.redact_domains: true",
		"--redact-domains",
		"sha256:",
	} {
		if !strings.Contains(design, want) {
			t.Errorf("docs/DESIGN.md is missing %q", want)
		}
	}

	for _, file := range []string{
		"internal/config/load_test.go",
		"internal/dashboard/dashboard_test.go",
		"cmd/warden-server/dashboard_test.go",
	} {
		body := readFile(t, file)
		var testName string
		switch file {
		case "internal/config/load_test.go":
			testName = "TestLoadServerDashboardRedactDomains"
		case "internal/dashboard/dashboard_test.go":
			testName = "TestBuildRedactsDomainsWhenEnabled"
		case "cmd/warden-server/dashboard_test.go":
			testName = "TestDashboardCLIRedactDomainsFlag"
		}
		if !strings.Contains(body, "func "+testName+"(") {
			t.Errorf("%s is missing %s", file, testName)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"（p66-next）",
		"(docs/acceptance/p66-next.md)",
		"（p65-next）",
		"(docs/acceptance/p65-next.md)",
		"`dashboard.redact_domains`",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"docs/acceptance/p65-next.md",
		"docs/acceptance/p66-next.md",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}
	if got := strings.Count(checklist, "docs/acceptance/p64-next.md"); got != 1 {
		t.Errorf("RELEASE-CHECKLIST.md indexes p64-next %d times, want 1", got)
	}

	acceptance := readFile(t, "docs/acceptance/p66-next.md")
	refs := regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`).FindAllString(acceptance, -1)
	if len(refs) < 5 {
		t.Fatalf("docs/acceptance/p66-next.md cites only %d tests: %v", len(refs), refs)
	}
	defined := definedGoTests(t)
	seen := map[string]bool{}
	for _, name := range refs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !defined[name] {
			t.Errorf("docs/acceptance/p66-next.md cites %s, which is not defined in any *_test.go", name)
		}
	}
}
