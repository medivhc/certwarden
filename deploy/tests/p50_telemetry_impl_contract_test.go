package tests

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/telemetry"
)

// productionWiring maps each catalog family to the call site that proves the
// production serve path emits it. The p49 catalog documented this manually;
// this test makes the Wired flag executable so a family cannot stay marked
// "production" after its only writer is removed (or vice versa).
var productionWiring = map[string]string{
	"certwarden_acme_attempts_total":           "ObserveACMEAttempt(",
	"certwarden_acme_fallbacks_total":          "ObserveACMFallback(",
	"certwarden_agent_last_seen_seconds":       "SetAgentLastSeenSeries(",
	"certwarden_agents_total":                  "SetAgentTotal(",
	"certwarden_alert_silences_total":          "SetAlertSilences(",
	"certwarden_alerts_total":                  "SetAlertTotal(",
	"certwarden_certificate_expiry_seconds":    "SetCertificateExpiries(",
	"certwarden_certificates_total":            "SetCertificateTotal(",
	"certwarden_dashboard_certificates_total":  "SetDashboardCertificateState(",
	"certwarden_dashboard_drift_total":         "SetDashboardDrift(",
	"certwarden_dashboard_publish_total":       "ObserveDashboardPublish(",
	"certwarden_distribution_requests_total":   "DistributionMiddleware(",
	"certwarden_dns_present_seconds":           "ObserveDNS(",
	"certwarden_dns_present_total":             "ObserveDNS(",
	"certwarden_health_checks_total":           "ObserveHealth(",
	"certwarden_http_request_duration_seconds": "metrics.Middleware(",
	"certwarden_http_requests_total":           "metrics.Middleware(",
	"certwarden_orders_total":                  "ObserveOrder(",
	"certwarden_renewal_duration_seconds":      "ObserveRenewalDuration(",
	"certwarden_renewals_total":                "ObserveRenewal(",
	"certwarden_scheduler_tick_seconds":        "ObserveSchedulerTick(",
}

// TestP50TelemetryWiringMatchesCatalog closes the manual gap called out in the
// p49 acceptance report: every Wired=true family must have a real call site in
// internal/ or cmd/ (excluding tests and the telemetry package itself), and
// every reserved family must not. The HTTP and distribution families are wired
// through their middleware constructors, which in turn call ObserveHTTP and
// ObserveDistributionRequest.
func TestP50TelemetryWiringMatchesCatalog(t *testing.T) {
	source := readProductionGo(t)
	seen := make(map[string]bool, len(productionWiring))

	for _, family := range telemetry.Catalog() {
		call, ok := productionWiring[family.Name]
		if !ok {
			t.Errorf("catalog family %s has no production wiring mapping", family.Name)
			continue
		}
		seen[family.Name] = true
		wired := strings.Contains(source, call)
		if wired != family.Wired {
			t.Errorf("%s Wired=%v but production call %q found=%v", family.Name, family.Wired, call, wired)
		}
	}
	for name := range productionWiring {
		if !seen[name] {
			t.Errorf("production wiring mapping references unknown family %s", name)
		}
	}
}

// readProductionGo concatenates non-test Go sources under internal/ and cmd/.
// The telemetry package is excluded because its Observe*/Set* definitions are
// not evidence that serve calls them; the middleware constructor used by the
// HTTP families lives in internal/api.
func readProductionGo(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, root := range []string{"internal", "cmd"} {
		dir := filepath.Join(repoRoot, root)
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if path == filepath.Join(repoRoot, "internal", "telemetry") {
					return fs.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			b.Write(data)
			b.WriteByte('\n')
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	return b.String()
}
