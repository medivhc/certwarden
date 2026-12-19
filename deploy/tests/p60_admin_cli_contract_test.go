package tests

import (
	"regexp"
	"strings"
	"testing"
)

// TestP60AdminCLIContract locks the p60 management CLI work package: the seven
// previously reserved commands must stay wired to real implementations and the
// four read-only admin endpoints must remain documented and tested.
func TestP60AdminCLIContract(t *testing.T) {
	main := readFile(t, "cmd/warden-server/main.go")
	for _, want := range []string{
		"runKeysUI(ui, args[1:])",
		"runDNSCommandUI(ui, args[1:])",
		"runDomainCommandUI(ui, args[1:])",
		"runAgentCommandUI(ui, args[1:])",
		"runIssueUI(ui, args[1:])",
		"runOrderCommandUI(ui, args[1:])",
		"runCertCommandUI(ui, args[1:])",
	} {
		if !strings.Contains(main, want) {
			t.Errorf("cmd/warden-server/main.go is missing %q", want)
		}
	}
	if strings.Contains(main, `case "keys", "dns", "domain", "agent", "issue", "order", "cert":`) {
		t.Error("cmd/warden-server/main.go still routes management commands to ErrNotImplemented")
	}

	help := readFile(t, "cmd/warden-server/help.go")
	for _, stale := range []string{"Reserved commands (not implemented)", "reserved command (not implemented)", "reservedServerCommands"} {
		if strings.Contains(help, stale) {
			t.Errorf("cmd/warden-server/help.go still contains reserved stub wording %q", stale)
		}
	}
	for _, cmd := range []string{"keys", "dns", "domain", "agent", "issue", "order", "cert"} {
		if !strings.Contains(help, `"`+cmd+`": {`) {
			t.Errorf("cmd/warden-server/help.go has no command spec for %s", cmd)
		}
	}

	admin := readFile(t, "internal/api/admin.go")
	for _, want := range []string{
		"func (a *AdminAPI) ListDNSProviders(",
		"func (a *AdminAPI) ListDomains(",
		"func (a *AdminAPI) GetOrder(",
		"func (a *AdminAPI) ListCertificates(",
		"type dnsProviderList struct",
		"type domainList struct",
		"type adminOrder struct",
		"type adminCertificateList struct",
	} {
		if !strings.Contains(admin, want) {
			t.Errorf("internal/api/admin.go is missing %q", want)
		}
	}
	routes := readFile(t, "internal/api/routes.go")
	for _, want := range []string{
		`http.MethodGet, "/v1/admin/providers"`,
		`http.MethodGet, "/v1/admin/domains"`,
		`http.MethodGet, "/v1/admin/orders/{id}"`,
		`http.MethodGet, "/v1/admin/certificates"`,
	} {
		if !strings.Contains(routes, want) {
			t.Errorf("internal/api/routes.go is missing %q", want)
		}
	}
	for _, path := range []string{
		"internal/adminclient/client.go",
		"cmd/warden-server/admin_cli.go",
		"cmd/warden-server/keys.go",
		"internal/api/admin_control_plane_queries_test.go",
		"cmd/warden-server/admin_cli_test.go",
		"internal/auth/keyring_admin_test.go",
	} {
		if body := readFile(t, path); strings.TrimSpace(body) == "" {
			t.Errorf("%s is empty", path)
		}
	}

	spec := readFile(t, "docs/openapi.yaml")
	for _, want := range []string{
		"  /v1/admin/providers:",
		"  /v1/admin/domains:",
		"  /v1/admin/orders/{id}:",
		"  /v1/admin/certificates:",
		"DNSProviderList:",
		"DomainList:",
		"AdminOrder:",
		"AdminCertificate:",
		"AdminCertificateList:",
		"name: expiring",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("docs/openapi.yaml is missing %q", want)
		}
	}

	cli := readFile(t, "docs/CLI.md")
	for _, stale := range []string{
		"`keys`/`dns`/`domain`/`agent`/`issue`/`order`/`cert` | 未实现",
		"仍未接线：`keys`/`dns`/`domain`/`agent`/`issue`/`order`/`cert`",
	} {
		if strings.Contains(cli, stale) {
			t.Errorf("docs/CLI.md still says management commands are unimplemented: %q", stale)
		}
	}
	for _, want := range []string{
		"### 10.5 管理 CLI",
		"warden-server keys",
		"warden-server dns",
		"warden-server domain",
		"warden-server agent",
		"warden-server issue",
		"warden-server order",
		"warden-server cert",
		"| GET | `/v1/admin/providers` |",
		"| GET | `/v1/admin/domains` |",
		"| GET | `/v1/admin/certificates` |",
		"| GET | `/v1/admin/orders/{id}` |",
	} {
		if !strings.Contains(cli, want) {
			t.Errorf("docs/CLI.md is missing %q", want)
		}
	}

	deploy := readFile(t, "docs/DEPLOY.md")
	if strings.Contains(deploy, "管理命令尚未实现") {
		t.Error("docs/DEPLOY.md still says management commands are unimplemented")
	}
	for _, want := range []string{"warden-server dns", "warden-server keys list", "admin Unix socket"} {
		if !strings.Contains(deploy, want) {
			t.Errorf("docs/DEPLOY.md is missing %q", want)
		}
	}

	design := readFile(t, "docs/DESIGN.md")
	for _, want := range []string{
		"| GET | `/v1/admin/providers` |",
		"| GET | `/v1/admin/domains` |",
		"| GET | `/v1/admin/certificates` |",
		"internal/adminclient",
	} {
		if !strings.Contains(design, want) {
			t.Errorf("docs/DESIGN.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"（p60-admin-cli）",
		"(docs/acceptance/p60-admin-cli.md)",
		"GET /v1/admin/certificates",
		"internal/adminclient",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p60-admin-cli.md")
	refs := regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`).FindAllString(acceptance, -1)
	if len(refs) < 12 {
		t.Fatalf("docs/acceptance/p60-admin-cli.md cites only %d tests: %v", len(refs), refs)
	}
	defined := definedGoTests(t)
	seen := map[string]bool{}
	for _, name := range refs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !defined[name] {
			t.Errorf("docs/acceptance/p60-admin-cli.md cites %s, which is not defined in any *_test.go", name)
		}
	}
}
