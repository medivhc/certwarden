package tests

import (
	"strings"
	"testing"
)

// TestGARCGateWiring locks the p33 GA release-candidate gates into the
// Makefile, CI, and signed checklist. These gates are cheap, deterministic,
// and cover the two areas the GA audit called out: the durable alert
// lifecycle and OpenAPI/operator-doc consistency.
func TestGARCGateWiring(t *testing.T) {
	makefile := readFile(t, "Makefile")
	for _, want := range []string{
		"alert-lifecycle-e2e:",
		"-run TestLifecycleEndToEnd -v ./internal/alerts",
		"docs-consistency:",
		"$(GO) test -count=1 ./internal/api ./deploy/tests",
		"ga-acceptance: lint security-scan alert-lifecycle-e2e docs-consistency",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing %q", want)
		}
	}

	ci := readFile(t, ".github/workflows/ci.yml")
	for _, want := range []string{
		"make lint",
		"make security-scan",
		"make alert-lifecycle-e2e",
		"make docs-consistency",
	} {
		if !strings.Contains(ci, want) {
			t.Errorf(".github/workflows/ci.yml does not run %q", want)
		}
	}

	checklist := readFile(t, "RELEASE-CHECKLIST.md")
	for _, want := range []string{
		"make alert-lifecycle-e2e",
		"make docs-consistency",
		"docs/acceptance/p33-ga-rc.md",
		"恢复通知不受 ack/silence 影响",
	} {
		if !strings.Contains(checklist, want) {
			t.Errorf("RELEASE-CHECKLIST.md is missing %q", want)
		}
	}

	release := readFile(t, "docs/RELEASE.md")
	for _, want := range []string{
		"make alert-lifecycle-e2e",
		"make docs-consistency",
		"acceptance/p33-ga-rc.md",
	} {
		if !strings.Contains(release, want) {
			t.Errorf("docs/RELEASE.md is missing %q", want)
		}
	}

	e2e := readFile(t, "docs/E2E-ACCEPTANCE.md")
	for _, want := range []string{
		"make alert-lifecycle-e2e",
		"make docs-consistency",
		"acceptance/p33-ga-rc.md",
	} {
		if !strings.Contains(e2e, want) {
			t.Errorf("docs/E2E-ACCEPTANCE.md is missing %q", want)
		}
	}

	cli := readFile(t, "docs/CLI.md")
	for _, want := range []string{
		"warden-server alerts",
		"list/ack/silence/silences/unsilence/resolve",
	} {
		if !strings.Contains(cli, want) {
			t.Errorf("docs/CLI.md is missing %q", want)
		}
	}
	alerting := readFile(t, "docs/alerting.md")
	for _, want := range []string{
		"webhooks[]",
		"alert_state",
		"acceptance/p33-ga-rc.md",
	} {
		if !strings.Contains(alerting, want) {
			t.Errorf("docs/alerting.md is missing %q", want)
		}
	}
}

// TestAlertLifecycleE2EContract makes sure the acceptance test keeps driving
// the production stack instead of a mock: durable SQLite state, template
// rendering, a real HTTP receiver, and every lifecycle transition.
func TestAlertLifecycleE2EContract(t *testing.T) {
	source := readFile(t, "internal/alerts/e2e_test.go")
	for _, want := range []string{
		"func TestLifecycleEndToEnd",
		"store.Open(",
		"httptest.NewServer",
		"alerts.NewWebhook",
		"alerts.ParseTemplates",
		"alerts.NewLifecycle",
		"Acknowledge",
		"Silence",
		"ReconcileExpiry",
		"ResolveRenewal",
		"Tick",
		"StatusAcknowledged",
		"StatusResolved",
		"EventExpiryRecovered",
		"EventRenewalRecovered",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("internal/alerts/e2e_test.go is missing %q", want)
		}
	}
}

// TestGARCAcceptanceReport ensures the GA candidate ships a signed-off
// report rather than only CI logs. The report must name the commit/gates and
// record the residual limitations the release checklist requires.
func TestGARCAcceptanceReport(t *testing.T) {
	report := readFile(t, "docs/acceptance/p33-ga-rc.md")
	for _, want := range []string{
		"# p33 GA 候选验收报告",
		"p33-ga-rc",
		"alert-lifecycle-e2e",
		"docs-consistency",
		"go test ./...",
		"go vet ./...",
		"gofmt",
		"已知限制",
		"签字",
		"docs/acceptance/p33-ga-rc.md",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("docs/acceptance/p33-ga-rc.md is missing %q", want)
		}
	}
	alerting := readFile(t, "docs/alerting.md")
	if !strings.Contains(alerting, "acceptance/p33-ga-rc.md") {
		t.Error("docs/alerting.md does not link the GA acceptance report")
	}
}

// TestSchemaV2DocsMatchStorage prevents the release notes from drifting back
// to schema v1 after the alert lifecycle tables landed.
func TestSchemaV2DocsMatchStorage(t *testing.T) {
	schema := readFile(t, "internal/store/schema.sql")
	for _, want := range []string{
		"certwarden schema v2",
		"CREATE TABLE IF NOT EXISTS alert_state",
		"CREATE TABLE IF NOT EXISTS alert_silences",
	} {
		if !strings.Contains(schema, want) {
			t.Errorf("internal/store/schema.sql is missing %q", want)
		}
	}
	if !strings.Contains(readFile(t, "internal/store/sqlite.go"), "schemaVersion = 2") {
		t.Error("internal/store/sqlite.go no longer declares schemaVersion = 2")
	}
	release := readFile(t, "docs/RELEASE.md")
	if !strings.Contains(release, "当前 schema 为 **v2**") {
		t.Error("docs/RELEASE.md does not document the current schema v2")
	}
	if !strings.Contains(readFile(t, "docs/QUICKSTART.md"), "certwarden.db (schema 2)") {
		t.Error("docs/QUICKSTART.md still shows a stale schema version")
	}
	normalized := strings.Join(strings.Fields(readFile(t, "docs/alerting.md")), " ")
	if strings.Contains(normalized, "跨档位或续期成功时发送") {
		t.Error("docs/alerting.md still claims cross-tier escalation emits a recovery event")
	}
	if !strings.Contains(normalized, "跨档位只静默关闭旧档位") {
		t.Error("docs/alerting.md does not document silent cross-tier resolution")
	}
}
