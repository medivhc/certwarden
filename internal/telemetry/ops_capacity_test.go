package telemetry

import (
	"strings"
	"testing"
	"time"
)

// TestOpsCapacityMetrics covers the p55 additions: renewal attempt duration,
// durable alert state counts, and active silences.
func TestOpsCapacityMetrics(t *testing.T) {
	m := NewMetrics()
	m.ObserveRenewalDuration("timeout", 1500*time.Millisecond)
	m.ObserveRenewalDuration("succeeded", 250*time.Millisecond)
	m.SetAlertTotal("firing", 3)
	m.SetAlertTotal("acknowledged", 1)
	m.SetAlertTotal("resolved", 7)
	m.SetAlertSilences(2)

	out := m.Render()
	for _, want := range []string{
		"# HELP certwarden_renewal_duration_seconds Duration of the last renewal attempt in seconds.",
		"# TYPE certwarden_renewal_duration_seconds gauge",
		`certwarden_renewal_duration_seconds{result="succeeded"} 0.25`,
		`certwarden_renewal_duration_seconds{result="timeout"} 1.5`,
		"# HELP certwarden_alerts_total Durable alert records by lifecycle status.",
		"# TYPE certwarden_alerts_total gauge",
		`certwarden_alerts_total{status="acknowledged"} 1`,
		`certwarden_alerts_total{status="firing"} 3`,
		`certwarden_alerts_total{status="resolved"} 7`,
		"# HELP certwarden_alert_silences_total Active alert silences.",
		"# TYPE certwarden_alert_silences_total gauge",
		"certwarden_alert_silences_total 2",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Render missing %q\n%s", want, out)
		}
	}

	// Gauges replace, so a resolved backlog shrinking to zero must be visible.
	m.SetAlertTotal("resolved", 0)
	if got := m.Render(); !strings.Contains(got, `certwarden_alerts_total{status="resolved"} 0`) {
		t.Fatalf("resolved gauge did not replace:\n%s", got)
	}
}
