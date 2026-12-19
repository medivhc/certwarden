package tests

import (
	"regexp"
	"strings"
	"testing"
)

// TestP59AdminControlPlaneContract locks the p59 management control plane:
// the four previously reserved admin endpoints must stay implemented in the
// Go handlers, published in OpenAPI, documented in CLI/DESIGN, and covered by
// acceptance evidence that cites resolvable tests.
func TestP59AdminControlPlaneContract(t *testing.T) {
	admin := readFile(t, "internal/api/admin.go")
	for _, want := range []string{
		"func (a *AdminAPI) AddDNSProvider(",
		"func (a *AdminAPI) AddDomain(",
		"func (a *AdminAPI) Backup(",
		"func (a *AdminAPI) Verify(",
		`a.audit(r, "provider.upsert"`,
		`a.audit(r, "domain.upsert"`,
		`a.audit(r, "backup.create"`,
		`a.audit(r, "verify.run"`,
		"a.MasterKey.EncryptConfig(",
		"backup.Create(",
		"recovery.Verify(",
	} {
		if !strings.Contains(admin, want) {
			t.Errorf("internal/api/admin.go is missing %q", want)
		}
	}
	if strings.Contains(admin, "currently returns 501") || strings.Contains(admin, "NotImplemented") {
		t.Error("internal/api/admin.go still treats the p59 admin endpoints as reserved 501 stubs")
	}

	for _, evidence := range []struct {
		file string
		want []string
	}{
		{"internal/cryptox/cryptox.go", []string{"EncryptConfig(", "DecryptConfig(", "certwarden:v1:dns-provider:"}},
		{"internal/store/dns.go", []string{"UpsertDNSProvider(", "UpsertDomain(", "ListDNSProviders(", "ListDomains("}},
		{"internal/store/store.go", []string{"UpsertDNSProvider(", "ListDNSProviders(", "UpsertDomain(", "ListDomains("}},
		{"cmd/warden-server/acme.go", []string{"registerStoredDNSProviders", "DecryptConfig(", "factory.Register("}},
		{"cmd/warden-server/serve.go", []string{"adminAPI.DataDir = cfg.DataDir", "adminAPI.BackupDir = cfg.BackupDir", "adminAPI.MasterKey = master"}},
		{"internal/config/load.go", []string{"BackupDir", `filepath.Join(c.DataDir, "backups")`}},
	} {
		body := readFile(t, evidence.file)
		for _, want := range evidence.want {
			if !strings.Contains(body, want) {
				t.Errorf("%s is missing %q", evidence.file, want)
			}
		}
	}

	spec := readFile(t, "docs/openapi.yaml")
	for _, want := range []string{
		"  /v1/admin/providers:",
		"  /v1/admin/domains:",
		"  /v1/admin/backup:",
		"  /v1/admin/verify:",
		"CreateDNSProviderRequest",
		"DNSProviderResponse",
		"CreateDomainRequest",
		"DomainResponse",
		"BackupResponse",
		"VerifyRequest",
		"VerifyReport",
		"CertificateResult",
		"additionalProperties: false",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("docs/openapi.yaml is missing %q", want)
		}
	}
	for _, path := range []string{"/v1/admin/providers", "/v1/admin/domains", "/v1/admin/backup", "/v1/admin/verify"} {
		start := strings.Index(spec, "  "+path+":")
		if start < 0 {
			t.Fatalf("docs/openapi.yaml is missing %s", path)
		}
		rest := spec[start:]
		next := strings.Index(rest[len("  "+path+":"):], "\n  /")
		block := rest
		if next >= 0 {
			block = rest[:len("  "+path+":")+next]
		}
		if strings.Contains(block, `"501"`) {
			t.Errorf("docs/openapi.yaml %s still advertises 501", path)
		}
	}

	cli := readFile(t, "docs/CLI.md")
	for _, want := range []string{
		"`provider.upsert`",
		"`domain.upsert`",
		"`backup.create`",
		"`verify.run`",
		"`/v1/admin/providers`",
		"`/v1/admin/domains`",
		"`/v1/admin/backup`",
		"`/v1/admin/verify`",
		"`backup_dir`",
		"`CreateDNSProviderRequest`",
		"`VerifyReport`",
	} {
		if !strings.Contains(cli, want) {
			t.Errorf("docs/CLI.md is missing %q", want)
		}
	}

	design := readFile(t, "docs/DESIGN.md")
	if strings.Contains(design, "/v1/admin/dns-providers") {
		t.Error("docs/DESIGN.md still references stale /v1/admin/dns-providers route")
	}
	for _, want := range []string{
		"/v1/admin/providers",
		"/v1/admin/domains",
		"/v1/admin/backup",
		"/v1/admin/verify",
		"backup_dir",
	} {
		if !strings.Contains(design, want) {
			t.Errorf("docs/DESIGN.md is missing %q", want)
		}
	}
	if strings.Contains(design, "`backup` | 生成一致性备份包") && !strings.Contains(design, "backup.Create") {
		t.Error("docs/DESIGN.md backup row is not aligned with backup.Create semantics")
	}

	example := readFile(t, "deploy/examples/server.yaml")
	if !strings.Contains(example, "backup_dir:") {
		t.Error("deploy/examples/server.yaml does not document backup_dir")
	}

	report := readFile(t, "docs/ACCEPTANCE-AUDIT.md")
	for _, want := range []string{
		"`provider.upsert`",
		"`domain.upsert`",
		"`backup.create`",
		"`verify.run`",
		"TestAdminProviderUpsertEncryptsConfigAndAudits",
		"TestAdminDomainUpsertValidationAndAudit",
		"TestAdminBackupCreatesArchiveAndAudits",
		"TestAdminVerifyReportsAndAudits",
		"acceptance/p59-admin-control-plane.md",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("docs/ACCEPTANCE-AUDIT.md is missing %q", want)
		}
	}

	changelog := readFile(t, "CHANGELOG.md")
	for _, want := range []string{
		"p59-admin-control-plane",
		"docs/acceptance/p59-admin-control-plane.md",
		"p58-audit-retention",
		"docs/acceptance/p58-audit-retention.md",
	} {
		if !strings.Contains(changelog, want) {
			t.Errorf("CHANGELOG.md is missing %q", want)
		}
	}

	acceptance := readFile(t, "docs/acceptance/p59-admin-control-plane.md")
	refs := regexp.MustCompile(`\bTest[A-Za-z0-9_]+\b`).FindAllString(acceptance, -1)
	if len(refs) < 12 {
		t.Fatalf("docs/acceptance/p59-admin-control-plane.md cites only %d tests: %v", len(refs), refs)
	}
	defined := definedGoTests(t)
	seen := map[string]bool{}
	for _, name := range refs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !defined[name] {
			t.Errorf("docs/acceptance/p59-admin-control-plane.md cites %s, which is not defined in any *_test.go", name)
		}
	}
}
