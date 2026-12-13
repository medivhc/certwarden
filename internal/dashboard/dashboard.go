// Package dashboard builds and publishes the static certificate expiry
// dashboard.
package dashboard

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// Certificate states rendered by the dashboard. They are derived from the
// certificate row plus the configured warning/critical thresholds; the stored
// status alone cannot describe an active certificate that has passed NotAfter.
const (
	StateOK       = "ok"
	StateWarning  = "warning"
	StateCritical = "critical"
	StateExpired  = "expired"
	StateRevoked  = "revoked"
)

// Default thresholds and refresh cadence mirror the server.yaml defaults.
const (
	DefaultWarning  = 30 * 24 * time.Hour
	DefaultCritical = 7 * 24 * time.Hour
	DefaultRefresh  = 60 * time.Second
)

//go:embed assets/index.html assets/styles.css assets/app.js
var assets embed.FS

// DataSource is the read-only projection used to build a snapshot.
type DataSource interface {
	ListCertificates(ctx context.Context) ([]*model.Certificate, error)
	ListCertificateNames(ctx context.Context, certID string) ([]string, error)
	ListAgents(ctx context.Context) ([]*model.Agent, error)
	ListRenewals(ctx context.Context, certID string) ([]*model.Renewal, error)
	ListReports(ctx context.Context, certID string) ([]*model.AgentReport, error)
}

// Builder produces a snapshot and its rendered files.
type Builder interface {
	Build(ctx context.Context, now time.Time) (*protocol.Snapshot, error)
	Render(ctx context.Context, s *protocol.Snapshot) (map[string][]byte, error)
}

// Publisher writes rendered dashboard files to a page directory.
type Publisher interface {
	Publish(ctx context.Context, files map[string][]byte) error
}

// Service implements Builder against a DataSource.
type Service struct {
	data     DataSource
	now      func() time.Time
	warning  time.Duration
	critical time.Duration
}

// NewService constructs a dashboard builder.
func NewService(data DataSource) *Service {
	return &Service{
		data:     data,
		now:      time.Now,
		warning:  DefaultWarning,
		critical: DefaultCritical,
	}
}

// SetThresholds configures the warning/critical boundaries. Non-positive
// values keep the documented defaults. A critical value above warning is
// clamped to warning so the dashboard can never label a certificate critical
// before warning.
func (s *Service) SetThresholds(warning, critical time.Duration) {
	if s == nil {
		return
	}
	if warning <= 0 {
		warning = DefaultWarning
	}
	if critical <= 0 {
		critical = DefaultCritical
	}
	if critical > warning {
		critical = warning
	}
	s.warning = warning
	s.critical = critical
}

// SetClock is primarily useful for deterministic tests.
func (s *Service) SetClock(now func() time.Time) {
	if s == nil || now == nil {
		return
	}
	s.now = now
}

// Build implements Builder.
func (s *Service) Build(ctx context.Context, now time.Time) (*protocol.Snapshot, error) {
	if s == nil || s.data == nil {
		return nil, errors.New("dashboard: data source is not configured")
	}
	if now.IsZero() {
		now = s.now().UTC()
	}
	now = now.UTC()
	certs, err := s.data.ListCertificates(ctx)
	if err != nil {
		return nil, fmt.Errorf("dashboard: list certificates: %w", err)
	}
	agents, err := s.data.ListAgents(ctx)
	if err != nil {
		return nil, fmt.Errorf("dashboard: list agents: %w", err)
	}
	allReports, err := s.data.ListReports(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("dashboard: list reports: %w", err)
	}

	names := make(map[string]*model.Agent, len(agents))
	for _, agent := range agents {
		if agent != nil {
			names[agent.ID] = agent
		}
	}
	reportsByCert := make(map[string][]*model.AgentReport)
	reportsByAgent := make(map[string][]*model.AgentReport)
	for _, report := range allReports {
		if report == nil {
			continue
		}
		reportsByCert[report.CertificateID] = append(reportsByCert[report.CertificateID], report)
		reportsByAgent[report.AgentID] = append(reportsByAgent[report.AgentID], report)
	}

	snapshot := &protocol.Snapshot{
		GeneratedAt:  now,
		Certificates: make([]protocol.CertRow, 0, len(certs)),
		Agents:       make([]protocol.AgentRow, 0, len(agents)),
	}
	snapshot.Summary.Total = len(certs)

	sortedCerts := append([]*model.Certificate(nil), certs...)
	sort.SliceStable(sortedCerts, func(i, j int) bool {
		a, b := sortedCerts[i], sortedCerts[j]
		if a == nil || b == nil {
			return b != nil
		}
		if !a.NotAfter.Equal(b.NotAfter) {
			return a.NotAfter.Before(b.NotAfter)
		}
		return a.ID < b.ID
	})
	for _, cert := range sortedCerts {
		if cert == nil {
			continue
		}
		certNames, err := s.data.ListCertificateNames(ctx, cert.ID)
		if err != nil {
			return nil, fmt.Errorf("dashboard: list names for %s: %w", cert.ID, err)
		}
		if len(certNames) == 0 {
			certNames = []string{cert.PrimaryDomain}
		}
		renewals, err := s.data.ListRenewals(ctx, cert.ID)
		if err != nil {
			return nil, fmt.Errorf("dashboard: list renewals for %s: %w", cert.ID, err)
		}
		row := protocol.CertRow{
			ID:             cert.ID,
			PrimaryDomain:  cert.PrimaryDomain,
			Names:          append([]string(nil), certNames...),
			Issuer:         cert.Issuer,
			NotAfter:       cert.NotAfter.UTC(),
			DaysLeft:       daysLeft(cert.NotAfter, now),
			State:          s.state(cert, now),
			CurrentVersion: cert.CurrentVersion,
			LastRenewal:    lastRenewal(renewals),
			Agents:         make([]protocol.AgentCertStatus, 0, len(reportsByCert[cert.ID])),
		}
		for _, report := range reportsByCert[cert.ID] {
			agent := names[report.AgentID]
			status := protocol.AgentCertStatus{
				AgentID:          report.AgentID,
				AgentName:        agentName(agent, report.AgentID),
				LastSeen:         report.LastSeenAt.UTC(),
				InstalledVersion: report.Version,
				Fingerprint:      report.FingerprintSHA256,
				ReloadStatus:     report.ReloadStatus,
				ReloadError:      report.ReloadError,
			}
			if status.LastSeen.IsZero() && agent != nil && agent.LastSeenAt != nil {
				status.LastSeen = agent.LastSeenAt.UTC()
			}
			status.Drift = report.Version != cert.CurrentVersion ||
				(report.FingerprintSHA256 != "" && cert.FingerprintSHA256 != "" &&
					report.FingerprintSHA256 != cert.FingerprintSHA256)
			row.Agents = append(row.Agents, status)
		}
		sort.SliceStable(row.Agents, func(i, j int) bool {
			if row.Agents[i].AgentName != row.Agents[j].AgentName {
				return row.Agents[i].AgentName < row.Agents[j].AgentName
			}
			return row.Agents[i].AgentID < row.Agents[j].AgentID
		})

		switch row.State {
		case StateOK:
			snapshot.Summary.OK++
		case StateWarning:
			snapshot.Summary.Warning++
		case StateCritical:
			snapshot.Summary.Critical++
		case StateExpired:
			snapshot.Summary.Expired++
		case StateRevoked:
			snapshot.Summary.Revoked++
		}
		for _, agent := range row.Agents {
			if agent.Drift {
				snapshot.Summary.Drift++
				break
			}
		}
		snapshot.Certificates = append(snapshot.Certificates, row)
	}

	sortedAgents := append([]*model.Agent(nil), agents...)
	sort.SliceStable(sortedAgents, func(i, j int) bool {
		a, b := sortedAgents[i], sortedAgents[j]
		if a == nil || b == nil {
			return b != nil
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
	for _, agent := range sortedAgents {
		if agent == nil {
			continue
		}
		reports := reportsByAgent[agent.ID]
		row := protocol.AgentRow{
			ID:                    agent.ID,
			Name:                  agent.Name,
			Version:               agent.Version,
			InstalledCertificates: installedCertificates(reports),
		}
		if len(reports) > 0 {
			latest := newestReport(reports)
			row.LastSeen = latest.LastSeenAt.UTC()
			row.LastReloadStatus = latest.ReloadStatus
		}
		if agent.LastSeenAt != nil && (row.LastSeen.IsZero() || agent.LastSeenAt.After(row.LastSeen)) {
			row.LastSeen = agent.LastSeenAt.UTC()
		}
		snapshot.Agents = append(snapshot.Agents, row)
	}
	return snapshot, nil
}

// Render implements Builder. status.json is generated from the snapshot while
// the page assets come from the embedded copy of the reviewed dashboard
// prototype, so an installed binary does not depend on the source tree.
func (s *Service) Render(_ context.Context, snapshot *protocol.Snapshot) (map[string][]byte, error) {
	if snapshot == nil {
		return nil, errors.New("dashboard: snapshot is required")
	}
	body, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("dashboard: encode snapshot: %w", err)
	}
	files := map[string][]byte{
		"status.json": append(body, '\n'),
	}
	for _, name := range []string{"index.html", "styles.css", "app.js"} {
		data, err := assets.ReadFile("assets/" + name)
		if err != nil {
			return nil, fmt.Errorf("dashboard: read embedded %s: %w", name, err)
		}
		files[name] = data
	}
	return files, nil
}

func (s *Service) state(cert *model.Certificate, now time.Time) string {
	if cert.Status == model.CertificateRevoked {
		return StateRevoked
	}
	if cert.Status == model.CertificateExpired {
		return StateExpired
	}
	if !cert.NotAfter.IsZero() && !cert.NotAfter.After(now) {
		return StateExpired
	}
	left := daysLeft(cert.NotAfter, now)
	criticalDays := int(math.Ceil(s.critical.Hours() / 24))
	warningDays := int(math.Ceil(s.warning.Hours() / 24))
	switch {
	case left <= criticalDays:
		return StateCritical
	case left <= warningDays:
		return StateWarning
	default:
		return StateOK
	}
}

func daysLeft(notAfter, now time.Time) int {
	if notAfter.IsZero() {
		return 0
	}
	days := int(math.Ceil(notAfter.Sub(now).Hours() / 24))
	if days < 0 {
		return 0
	}
	return days
}

func lastRenewal(renewals []*model.Renewal) *protocol.Renewal {
	var latest *model.Renewal
	for _, renewal := range renewals {
		if renewal == nil {
			continue
		}
		if latest == nil || renewal.CreatedAt.After(latest.CreatedAt) {
			latest = renewal
		}
	}
	if latest == nil {
		return nil
	}
	return &protocol.Renewal{
		ID:          latest.ID,
		Trigger:     string(latest.Trigger),
		Status:      string(latest.Status),
		ScheduledAt: latest.ScheduledAt.UTC(),
		StartedAt:   utcPtr(latest.StartedAt),
		FinishedAt:  utcPtr(latest.FinishedAt),
		Error:       latest.Error,
	}
}

func newestReport(reports []*model.AgentReport) *model.AgentReport {
	var latest *model.AgentReport
	for _, report := range reports {
		if report == nil {
			continue
		}
		if latest == nil || report.LastSeenAt.After(latest.LastSeenAt) ||
			(report.LastSeenAt.Equal(latest.LastSeenAt) && report.InstalledAt.After(latest.InstalledAt)) {
			latest = report
		}
	}
	return latest
}

func installedCertificates(reports []*model.AgentReport) int {
	seen := make(map[string]struct{}, len(reports))
	for _, report := range reports {
		if report != nil && report.CertificateID != "" {
			seen[report.CertificateID] = struct{}{}
		}
	}
	return len(seen)
}

func agentName(agent *model.Agent, fallback string) string {
	if agent != nil && agent.Name != "" {
		return agent.Name
	}
	return fallback
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	return &utc
}
