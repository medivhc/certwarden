package prometheus

import (
	"os"
	"regexp"
	"testing"

	"gopkg.in/yaml.v3"
)

type ruleFile struct {
	Groups []struct {
		Name  string `yaml:"name"`
		Rules []struct {
			Alert       string            `yaml:"alert"`
			Expr        string            `yaml:"expr"`
			For         string            `yaml:"for"`
			Labels      map[string]string `yaml:"labels"`
			Annotations map[string]string `yaml:"annotations"`
		} `yaml:"rules"`
	} `yaml:"groups"`
}

func TestAlertRulesParseAndCoverCoreSignals(t *testing.T) {
	raw, err := os.ReadFile("certwarden.rules.yaml")
	if err != nil {
		t.Fatalf("read rules: %v", err)
	}
	var file ruleFile
	if err := yaml.Unmarshal(raw, &file); err != nil {
		t.Fatalf("parse rules: %v", err)
	}
	if len(file.Groups) == 0 {
		t.Fatal("no rule groups")
	}

	known := map[string]bool{
		"certwarden_certificate_expiry_seconds":    true,
		"certwarden_renewals_total":                true,
		"certwarden_scheduler_tick_seconds":        true,
		"certwarden_orders_total":                  true,
		"certwarden_acme_attempts_total":           true,
		"certwarden_acme_fallbacks_total":          true,
		"certwarden_distribution_requests_total":   true,
		"certwarden_dns_present_total":             true,
		"certwarden_dns_present_seconds":           true,
		"certwarden_dashboard_publish_total":       true,
		"certwarden_certificates_total":            true,
		"certwarden_agent_last_seen_seconds":       true,
		"certwarden_health_checks_total":           true,
		"certwarden_http_requests_total":           true,
		"certwarden_http_request_duration_seconds": true,
	}
	metric := regexp.MustCompile(`certwarden_[a-z_]+`)
	alerts := make(map[string]bool)
	for _, group := range file.Groups {
		if group.Name == "" {
			t.Fatal("rule group has no name")
		}
		for _, rule := range group.Rules {
			if rule.Alert == "" || rule.Expr == "" || rule.For == "" {
				t.Fatalf("incomplete rule in %s: %+v", group.Name, rule)
			}
			severity := rule.Labels["severity"]
			if severity != "warning" && severity != "critical" && severity != "info" {
				t.Fatalf("%s has invalid severity %q", rule.Alert, severity)
			}
			if rule.Annotations["summary"] == "" || rule.Annotations["description"] == "" {
				t.Fatalf("%s is missing annotations", rule.Alert)
			}
			alerts[rule.Alert] = true
			for _, name := range metric.FindAllString(rule.Expr, -1) {
				if !known[name] {
					t.Fatalf("%s references unknown metric %s", rule.Alert, name)
				}
			}
		}
	}

	for _, want := range []string{
		"CertwardenServerDown",
		"CertwardenCertificateExpiringSoon",
		"CertwardenCertificateExpiryCritical",
		"CertwardenRenewalFailure",
		"CertwardenRenewalFailureRepeated",
		"CertwardenDistributionErrors",
	} {
		if !alerts[want] {
			t.Fatalf("missing required alert %s", want)
		}
	}
}
