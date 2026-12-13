package prometheus

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/medivhc/certwarden/internal/telemetry"
)

// metricLabelSchema is the monitoring contract between internal/telemetry and
// the alert rules. Adding a metric or label requires updating this table and
// the operator documentation.
var metricLabelSchema = map[string][]string{
	"certwarden_certificate_expiry_seconds":    {"domain"},
	"certwarden_renewals_total":                {"result"},
	"certwarden_scheduler_tick_seconds":        nil,
	"certwarden_orders_total":                  {"challenge", "status"},
	"certwarden_acme_attempts_total":           {"ca", "result"},
	"certwarden_acme_fallbacks_total":          {"from", "to"},
	"certwarden_distribution_requests_total":   {"code"},
	"certwarden_dns_present_total":             {"provider", "result"},
	"certwarden_dns_present_seconds":           {"provider", "result"},
	"certwarden_dashboard_publish_total":       {"result"},
	"certwarden_dashboard_certificates_total":  {"state"},
	"certwarden_dashboard_drift_total":         nil,
	"certwarden_certificates_total":            {"status"},
	"certwarden_agents_total":                  {"status"},
	"certwarden_agent_last_seen_seconds":       {"agent"},
	"certwarden_health_checks_total":           {"status"},
	"certwarden_http_requests_total":           {"code", "method"},
	"certwarden_http_request_duration_seconds": {"code", "method"},
}

// TestTelemetryMatchesRuleSchema renders every metric family and compares the
// exposed names and label sets with the schema used by the rules.
func TestTelemetryMatchesRuleSchema(t *testing.T) {
	m := telemetry.NewMetrics()
	m.ObserveCertificateExpiry("example.com", 3600)
	m.ObserveRenewal("failed")
	m.ObserveSchedulerTick(2 * time.Second)
	m.ObserveOrder("invalid", "dns-01")
	m.ObserveACMEAttempt("letsencrypt", "success")
	m.ObserveACMFallback("letsencrypt", "internal")
	m.ObserveDistributionRequest("500")
	m.ObserveDNS("cloudflare", "error", time.Second)
	m.ObserveDashboardPublish("failed")
	m.SetCertificateExpiries(map[string]float64{"example.com": 3600})
	m.SetDashboardCertificateState("ok", 10)
	m.SetDashboardDrift(1)
	m.SetCertificateTotal("active", 10)
	m.SetAgentTotal("active", 2)
	m.SetAgentLastSeen("edge-1", time.Unix(1700000000, 0))
	m.SetAgentLastSeenSeries(map[string]time.Time{"edge-1": time.Unix(1700000000, 0)})
	m.ObserveHealth("not_ready")
	m.ObserveHTTP("GET", 503, 10*time.Millisecond)

	exposed := parseExposition(t, m.Render())
	if len(exposed) != len(metricLabelSchema) {
		t.Fatalf("telemetry exposes %d families, schema has %d: %v", len(exposed), len(metricLabelSchema), sortedKeys(exposed))
	}
	for name, labels := range exposed {
		want, ok := metricLabelSchema[name]
		if !ok {
			t.Errorf("telemetry exposes undocumented metric %s", name)
			continue
		}
		if got, expected := strings.Join(sortedCopy(labels), ","), strings.Join(sortedCopy(want), ","); got != expected {
			t.Errorf("%s labels = %q, want %q", name, got, expected)
		}
	}
	for name := range metricLabelSchema {
		if _, ok := exposed[name]; !ok {
			t.Errorf("schema documents %s but telemetry does not expose it", name)
		}
	}
}

// TestAlertRulesReferenceKnownMetricsAndLabels prevents typo-driven dead
// alerts: every selector must target an emitted family and use its real labels.
func TestAlertRulesReferenceKnownMetricsAndLabels(t *testing.T) {
	file := loadRuleFile(t)
	selector := regexp.MustCompile(`(certwarden_[a-z_]+)\{([^}]*)\}`)
	label := regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)\s*(=~|!~|!=|=)`)
	bareMetric := regexp.MustCompile(`certwarden_[a-z_]+`)

	for _, group := range file.Groups {
		for _, rule := range group.Rules {
			for _, name := range bareMetric.FindAllString(rule.Expr, -1) {
				if _, ok := metricLabelSchema[name]; !ok {
					t.Errorf("%s references unknown metric %s", rule.Alert, name)
				}
			}
			for _, match := range selector.FindAllStringSubmatch(rule.Expr, -1) {
				name, rawLabels := match[1], match[2]
				allowed, ok := metricLabelSchema[name]
				if !ok {
					t.Errorf("%s selects unknown metric %s", rule.Alert, name)
					continue
				}
				allowedSet := make(map[string]bool, len(allowed))
				for _, key := range allowed {
					allowedSet[key] = true
				}
				for _, labelMatch := range label.FindAllStringSubmatch(rawLabels, -1) {
					key := labelMatch[1]
					if !allowedSet[key] {
						t.Errorf("%s selects %s with unknown label %q (allowed: %v)", rule.Alert, name, key, allowed)
					}
				}
			}
		}
	}
}

// TestAlertRuleMetadataAndRunbooks keeps rule identifiers unique, requires
// routable metadata, and verifies every runbook link points at a real file and
// heading.
func TestAlertRuleMetadataAndRunbooks(t *testing.T) {
	file := loadRuleFile(t)
	groups := make(map[string]bool)
	alerts := make(map[string]bool)

	for _, group := range file.Groups {
		if groups[group.Name] {
			t.Errorf("duplicate rule group %q", group.Name)
		}
		groups[group.Name] = true
		for _, rule := range group.Rules {
			if alerts[rule.Alert] {
				t.Errorf("duplicate alert name %q", rule.Alert)
			}
			alerts[rule.Alert] = true
			if rule.Labels["service"] != "certwarden" {
				t.Errorf("%s service label = %q, want certwarden", rule.Alert, rule.Labels["service"])
			}
			if rule.Labels["component"] == "" {
				t.Errorf("%s is missing a component label", rule.Alert)
			}
			if _, err := time.ParseDuration(rule.For); err != nil {
				t.Errorf("%s has invalid for=%q: %v", rule.Alert, rule.For, err)
			}
			runbook := strings.TrimSpace(rule.Annotations["runbook_url"])
			if runbook == "" {
				t.Errorf("%s is missing runbook_url", rule.Alert)
				continue
			}
			assertRunbookExists(t, rule.Alert, runbook)
		}
	}
	if len(alerts) == 0 {
		t.Fatal("no alerts parsed")
	}
}

// tierSeverity is the escalation contract for the three-tier alert ladder.
// Alertmanager routes and the self-test script rely on these values.
var tierSeverity = map[string]string{
	"L1": "info",
	"L2": "warning",
	"L3": "critical",
}

// TestAlertTierMatrix locks the three-tier escalation for the operator-critical
// scenarios: certificate expiry, renewal failure, and service unavailability.
// Every rule must carry a known tier that matches its severity, and each core
// scenario must expose all three tiers so an incident can escalate smoothly
// instead of jumping straight to a page.
func TestAlertTierMatrix(t *testing.T) {
	file := loadRuleFile(t)
	byScenario := make(map[string]map[string]string)

	for _, group := range file.Groups {
		for _, rule := range group.Rules {
			tier := rule.Labels["tier"]
			wantSeverity, ok := tierSeverity[tier]
			if !ok {
				t.Errorf("%s has invalid tier %q (want L1/L2/L3)", rule.Alert, tier)
				continue
			}
			if got := rule.Labels["severity"]; got != wantSeverity {
				t.Errorf("%s severity = %q, want %q for tier %s", rule.Alert, got, wantSeverity, tier)
			}
			scenario := rule.Labels["scenario"]
			if scenario == "" {
				t.Errorf("%s is missing a scenario label", rule.Alert)
				continue
			}
			if byScenario[scenario] == nil {
				byScenario[scenario] = make(map[string]string)
			}
			// A scenario may have more than one alert at the same tier (for
			// example ServerDown and ReadinessFailing are both L3). Presence is
			// what the escalation ladder needs, so keep the first name.
			if byScenario[scenario][tier] == "" {
				byScenario[scenario][tier] = rule.Alert
			}
		}
	}

	for _, scenario := range []string{"certificate-expiry", "renewal-failure", "service-unavailable"} {
		tiers := byScenario[scenario]
		if tiers == nil {
			t.Errorf("core scenario %q has no rules", scenario)
			continue
		}
		for _, tier := range []string{"L1", "L2", "L3"} {
			if tiers[tier] == "" {
				t.Errorf("core scenario %q is missing tier %s", scenario, tier)
			}
		}
	}
}

// TestREADMEScenarioDocCoversEveryRule keeps the operator-facing docs from
// drifting away from the loadable rules.
func TestREADMEScenarioDocCoversEveryRule(t *testing.T) {
	file := loadRuleFile(t)
	for _, name := range []string{"README.md", filepath.Join("..", "..", "docs", "MONITORING.md")} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		documented := make(map[string]bool)
		for _, match := range regexp.MustCompile(`Certwarden[A-Za-z0-9]+`).FindAllString(string(raw), -1) {
			documented[match] = true
		}
		for _, group := range file.Groups {
			for _, rule := range group.Rules {
				if !documented[rule.Alert] {
					t.Errorf("%s is missing alert %s", name, rule.Alert)
				}
			}
		}
	}
}

func loadRuleFile(t *testing.T) ruleFile {
	t.Helper()
	raw, err := os.ReadFile("certwarden.rules.yaml")
	if err != nil {
		t.Fatalf("read rules: %v", err)
	}
	var file ruleFile
	if err := yaml.Unmarshal(raw, &file); err != nil {
		t.Fatalf("parse rules: %v", err)
	}
	return file
}

func assertRunbookExists(t *testing.T, alert, rawURL string) {
	t.Helper()
	const prefix = "/medivhc/certwarden/blob/main/"
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Errorf("%s runbook URL %q: %v", alert, rawURL, err)
		return
	}
	if u.Host != "github.com" || !strings.HasPrefix(u.Path, prefix) {
		t.Errorf("%s runbook URL %q is not a main-branch GitHub link", alert, rawURL)
		return
	}
	rel := strings.TrimPrefix(u.Path, prefix)
	data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(rel)))
	if err != nil {
		t.Errorf("%s runbook file %s: %v", alert, rel, err)
		return
	}
	if u.Fragment == "" {
		return
	}
	anchors := markdownAnchors(string(data))
	if !anchors[u.Fragment] {
		t.Errorf("%s runbook anchor #%s not found in %s (have %v)", alert, u.Fragment, rel, sortedKeys(anchors))
	}
}

// markdownAnchors approximates GitHub's heading slugs closely enough for the
// Chinese/headings used in this repository.
func markdownAnchors(markdown string) map[string]bool {
	anchors := make(map[string]bool)
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#") {
			continue
		}
		heading := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		if heading == "" {
			continue
		}
		anchors[headingSlug(heading)] = true
	}
	return anchors
}

func headingSlug(heading string) string {
	var b strings.Builder
	lastHyphen := false
	for _, r := range strings.ToLower(heading) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastHyphen = false
		case r == ' ' || r == '-' || r == '_':
			if b.Len() > 0 && !lastHyphen {
				b.WriteByte('-')
				lastHyphen = true
			}
		default:
			// GitHub drops punctuation such as '.', '`', ':' and '/'.
		}
	}
	return strings.Trim(b.String(), "-")
}

func parseExposition(t *testing.T, text string) map[string][]string {
	t.Helper()
	families := make(map[string][]string)
	typeLine := regexp.MustCompile(`^# TYPE (certwarden_[a-z_]+) `)
	sampleLine := regexp.MustCompile(`^(certwarden_[a-z_]+)(?:\{([^}]*)\})? `)
	labelName := regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="`)
	for _, line := range strings.Split(text, "\n") {
		if match := typeLine.FindStringSubmatch(line); match != nil {
			families[match[1]] = nil
			continue
		}
		match := sampleLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		name := match[1]
		set, ok := families[name]
		if !ok {
			t.Fatalf("sample for %s appears before TYPE", name)
		}
		for _, lm := range labelName.FindAllStringSubmatch(match[2], -1) {
			if !contains(set, lm[1]) {
				set = append(set, lm[1])
			}
		}
		families[name] = set
	}
	return families
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func sortedCopy(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
