package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

// alertScenario is a named synthetic event used by `alert-test` to exercise
// receiver formatting for the faults covered by docs/RUNBOOK.md. Production
// emits renewal failures and tiered expiry warnings; the scenario preset fills
// in the human-readable metadata operators will see for each drill.
type alertScenario struct {
	Name        string
	Description string
	Type        string
	Severity    string
	Title       string
	Message     string
	Error       string
	Trigger     string
	Rule        string
	DaysLeft    int // negative omits days_left from the payload
}

const (
	defaultAlertScenario = "renewal"
	maxAlertRepeat       = 10000
)

var alertScenarioOrder = []string{
	"renewal",
	"expiry",
	"ca-disconnect",
	"disk-full",
	"clock-skew",
	"renewal-storm",
}

var alertScenarios = map[string]alertScenario{
	"expiry": {
		Name:        "expiry",
		Description: "tiered expiry warning produced by the alert rule ladder",
		Type:        alerts.EventExpiryWarning,
		Severity:    alerts.SeverityWarning,
		Title:       "certificate expiring in 14 days: example.com",
		Message:     "certificate example.com has 14 day(s) left and matched rule expiring-14d",
		Trigger:     "scheduler",
		Rule:        "expiring-14d",
		DaysLeft:    14,
	},
	"renewal": {
		Name:        "renewal",
		Description: "generic renewal failure for connectivity checks",
		Type:        alerts.EventRenewalFailed,
		Severity:    "error",
		Error:       "synthetic test alert",
		Trigger:     "manual",
		DaysLeft:    5,
	},
	"ca-disconnect": {
		Name:        "ca-disconnect",
		Description: "ACME directory/account unreachable; renewal blocked",
		Type:        alerts.EventRenewalFailed,
		Severity:    "critical",
		Title:       "CA unreachable: certificate renewal blocked",
		Message:     "The ACME directory or account endpoint is unreachable. Renewals stay failed until egress or CA availability recovers.",
		Error:       "acme: fetch directory: dial tcp 203.0.113.10:443: connect: connection timed out",
		Trigger:     "scheduler",
		DaysLeft:    5,
	},
	"disk-full": {
		Name:        "disk-full",
		Description: "data directory full; issued version cannot be persisted",
		Type:        alerts.EventRenewalFailed,
		Severity:    "critical",
		Title:       "storage full: renewal cannot write certificate version",
		Message:     "The data directory is out of space. Issued certificates cannot be saved and backups or restores may also fail.",
		Error:       "save version: write privkey.pem.enc: no space left on device",
		Trigger:     "scheduler",
		DaysLeft:    2,
	},
	"clock-skew": {
		Name:        "clock-skew",
		Description: "system clock outside the ACME nonce/validity window",
		Type:        alerts.EventRenewalFailed,
		Severity:    "error",
		Title:       "clock skew rejected by ACME",
		Message:     "System time differs from the CA time window. JWS nonces and certificate validity checks fail until NTP is restored.",
		Error:       "acme: badNonce: JWS anti-replay nonce is stale (check system clock)",
		Trigger:     "scheduler",
		DaysLeft:    12,
	},
	"renewal-storm": {
		Name:        "renewal-storm",
		Description: "many due renewals at once; sequential worker + CA rate limit",
		Type:        alerts.EventRenewalFailed,
		Severity:    "error",
		Title:       "renewal storm: due queue saturated",
		Message:     "Many certificates became due together. Renewal is sequential and the CA may rate-limit or reject new orders.",
		Error:       "acme: rate limited: too many certificates already issued (429)",
		Trigger:     "scheduler",
		DaysLeft:    20,
	},
}

func lookupAlertScenario(name string) (alertScenario, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		name = defaultAlertScenario
	}
	scenario, ok := alertScenarios[name]
	if !ok {
		return alertScenario{}, fmt.Errorf("unknown scenario %q (choose %s)", name, strings.Join(alertScenarioOrder, ", "))
	}
	return scenario, nil
}

// alertScenarioTable renders the --list-scenarios output.
func alertScenarioTable() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-16s %-16s %-9s %-5s %s\n", "SCENARIO", "TYPE", "SEVERITY", "DAYS", "DESCRIPTION")
	for _, name := range alertScenarioOrder {
		scenario := alertScenarios[name]
		days := "-"
		if scenario.DaysLeft >= 0 {
			days = fmt.Sprintf("%d", scenario.DaysLeft)
		}
		fmt.Fprintf(&b, "%-16s %-16s %-9s %-5s %s\n",
			scenario.Name, scenario.Type, scenario.Severity, days, scenario.Description)
	}
	return b.String()
}

func writeAlertScenarioTable(w io.Writer) {
	_, _ = io.WriteString(w, alertScenarioTable())
}

// event builds the payload skeleton for one scenario. The caller applies any
// explicit flag overrides afterwards.
func (s alertScenario) event(now time.Time, domain, certID, renewalID string) alerts.Event {
	event := alerts.Event{
		Schema:        alerts.Schema,
		Type:          s.Type,
		Severity:      s.Severity,
		Title:         s.Title,
		Message:       s.Message,
		SentAt:        now,
		CertificateID: certID,
		PrimaryDomain: domain,
		RenewalID:     renewalID,
		Trigger:       s.Trigger,
		Rule:          s.Rule,
		Error:         s.Error,
	}
	if event.Title == "" {
		event.Title = "certwarden synthetic alert: " + domain
	}
	if event.Message == "" {
		event.Message = "synthetic webhook test for " + domain
	}
	if s.DaysLeft >= 0 {
		days := s.DaysLeft
		event.DaysLeft = &days
	}
	return event
}
