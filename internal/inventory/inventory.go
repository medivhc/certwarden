// Package inventory projects the certificate store into the telemetry gauges
// that back the dashboard. The dashboard page and /metrics are generated from
// the same evaluator, so an operator can reconcile the two without guessing
// which threshold or expiry clock each one used.
package inventory

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/dashboard"
	"github.com/medivhc/certwarden/internal/model"
)

// Source is the read-only store projection used by the inventory refresh.
type Source interface {
	CertificateStatusCounts(ctx context.Context) (map[string]int, error)
	ListCertificateExpiry(ctx context.Context) ([]*model.Certificate, error)
	ListAgents(ctx context.Context) ([]*model.Agent, error)
	ListReports(ctx context.Context, certID string) ([]*model.AgentReport, error)
	ListAlerts(ctx context.Context, match alerts.Match) ([]alerts.Alert, error)
	ListSilences(ctx context.Context, now time.Time) ([]alerts.Silence, error)
}

// Metrics is the telemetry surface written by the inventory refresh.
type Metrics interface {
	SetCertificateTotal(status string, total int)
	SetCertificateExpiries(byDomain map[string]float64)
	SetDashboardCertificateState(state string, total int)
	SetDashboardDrift(total int)
	SetAgentTotal(status string, total int)
	SetAgentLastSeenSeries(byAgent map[string]time.Time)
	SetAlertTotal(status string, total int)
	SetAlertSilences(total int)
}

// AlertStatuses lists every durable lifecycle state. The projection always
// emits all three, including zero values, so a resolved backlog dropping to
// zero is visible instead of leaving a stale series behind.
var AlertStatuses = []string{alerts.StatusFiring, alerts.StatusAcknowledged, alerts.StatusResolved}

// Summary is the projection computed in one refresh. It is returned for tests
// and log lines; the gauges are already written when Refresh returns.
type Summary struct {
	Total       int
	States      map[string]int
	Drift       int
	Expiries    map[string]float64
	Agents      map[string]int
	AgentSeries int
	Alerts      map[string]int
	Silences    int
}

// Refresh reads the storage projection once and replaces the dashboard-derived
// gauges. Per-domain expiry series are replaced as a family so deleted
// certificates do not leave stale alerting labels. Revoked certificates are
// excluded from the expiry family: they are no longer expected to be renewed,
// so an expiry alert on them is a false positive.
func Refresh(ctx context.Context, src Source, metrics Metrics, now time.Time, thresholds dashboard.Thresholds) (Summary, error) {
	summary := Summary{
		States: make(map[string]int, len(dashboard.States)),
		Agents: map[string]int{
			string(model.AgentActive):  0,
			string(model.AgentRevoked): 0,
		},
		Alerts: make(map[string]int, len(AlertStatuses)),
	}
	for _, status := range AlertStatuses {
		summary.Alerts[status] = 0
	}
	if src == nil {
		return summary, errors.New("inventory: source is not configured")
	}
	if metrics == nil {
		return summary, errors.New("inventory: metrics sink is not configured")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	thresholds = thresholds.Normalize()

	statusCounts, err := src.CertificateStatusCounts(ctx)
	if err != nil {
		return summary, fmt.Errorf("inventory: count certificates: %w", err)
	}
	certs, err := src.ListCertificateExpiry(ctx)
	if err != nil {
		return summary, fmt.Errorf("inventory: list certificate expiry: %w", err)
	}
	reports, err := src.ListReports(ctx, "")
	if err != nil {
		return summary, fmt.Errorf("inventory: list agent reports: %w", err)
	}
	agents, err := src.ListAgents(ctx)
	if err != nil {
		return summary, fmt.Errorf("inventory: list agents: %w", err)
	}
	alertRows, err := src.ListAlerts(ctx, alerts.Match{})
	if err != nil {
		return summary, fmt.Errorf("inventory: list alerts: %w", err)
	}
	silences, err := src.ListSilences(ctx, now)
	if err != nil {
		return summary, fmt.Errorf("inventory: list alert silences: %w", err)
	}

	byID := make(map[string]*model.Certificate, len(certs))
	expiries := make(map[string]float64, len(certs))
	for _, state := range dashboard.States {
		summary.States[state] = 0
	}
	for _, cert := range certs {
		if cert == nil {
			continue
		}
		byID[cert.ID] = cert
		state, _ := dashboard.Evaluate(cert.Status, cert.NotAfter, now, thresholds)
		summary.States[state]++
		if cert.Status == model.CertificateRevoked {
			continue
		}
		seconds := dashboard.SecondsLeft(cert.NotAfter, now)
		if existing, ok := expiries[cert.PrimaryDomain]; !ok || seconds < existing {
			// Duplicate primary domains are unusual, but if they happen the
			// earliest expiry must win so an alert is never hidden.
			expiries[cert.PrimaryDomain] = seconds
		}
	}
	summary.Total = len(certs)
	summary.Expiries = expiries

	drift := make(map[string]struct{})
	reportSeen := make(map[string]time.Time)
	for _, report := range reports {
		if report == nil {
			continue
		}
		if at := reportLastSeen(report); at.After(reportSeen[report.AgentID]) {
			reportSeen[report.AgentID] = at
		}
		cert := byID[report.CertificateID]
		if cert == nil {
			continue
		}
		if report.Version != cert.CurrentVersion ||
			(report.FingerprintSHA256 != "" && cert.FingerprintSHA256 != "" &&
				report.FingerprintSHA256 != cert.FingerprintSHA256) {
			drift[report.CertificateID] = struct{}{}
		}
	}
	summary.Drift = len(drift)

	lastSeen := make(map[string]time.Time, len(agents))
	for _, agent := range agents {
		if agent == nil {
			continue
		}
		status := string(agent.Status)
		if status == "" {
			status = string(model.AgentActive)
		}
		summary.Agents[status]++
		if status == string(model.AgentRevoked) {
			// Revoked agents are intentionally offline; keeping them in the
			// stale series would page on-call forever.
			continue
		}
		at := agent.CreatedAt
		if agent.LastSeenAt != nil && agent.LastSeenAt.After(at) {
			at = *agent.LastSeenAt
		}
		if reportSeen[agent.ID].After(at) {
			at = reportSeen[agent.ID]
		}
		if at.IsZero() {
			continue
		}
		label := agent.Name
		if label == "" {
			label = agent.ID
		}
		if existing, ok := lastSeen[label]; !ok || at.After(existing) {
			lastSeen[label] = at
		}
	}
	summary.AgentSeries = len(lastSeen)

	for _, alert := range alertRows {
		if _, known := summary.Alerts[alert.Status]; known {
			summary.Alerts[alert.Status]++
		}
	}
	summary.Silences = len(silences)

	for status, total := range statusCounts {
		metrics.SetCertificateTotal(status, total)
	}
	metrics.SetCertificateExpiries(expiries)
	for _, state := range dashboard.States {
		metrics.SetDashboardCertificateState(state, summary.States[state])
	}
	metrics.SetDashboardDrift(summary.Drift)
	for status, total := range summary.Agents {
		metrics.SetAgentTotal(status, total)
	}
	metrics.SetAgentLastSeenSeries(lastSeen)
	for _, status := range AlertStatuses {
		metrics.SetAlertTotal(status, summary.Alerts[status])
	}
	metrics.SetAlertSilences(summary.Silences)
	return summary, nil
}

// reportLastSeen returns the most useful freshness timestamp on a report. The
// distribution API updates LastSeenAt on every sync; InstalledAt is the
// fallback for rows written before that column was populated.
func reportLastSeen(report *model.AgentReport) time.Time {
	if report == nil {
		return time.Time{}
	}
	if !report.LastSeenAt.IsZero() {
		return report.LastSeenAt
	}
	return report.InstalledAt
}
