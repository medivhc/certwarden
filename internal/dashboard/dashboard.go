// Package dashboard builds and publishes the static certificate expiry
// dashboard.
package dashboard

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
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

// States lists every derived state in summary order. The dashboard summary and
// telemetry gauges both iterate this list so all states are always emitted,
// including zero-valued ones.
var States = []string{StateOK, StateWarning, StateCritical, StateExpired, StateRevoked}

// Default thresholds and refresh cadence mirror the server.yaml defaults.
const (
	DefaultWarning  = 30 * 24 * time.Hour
	DefaultCritical = 7 * 24 * time.Hour
	DefaultRefresh  = 60 * time.Second
)

// Thresholds are the warning/critical windows used to classify a certificate.
// The dashboard and the telemetry inventory share this type and Evaluate so a
// certificate cannot be "warning" on the page but "critical" in /metrics.
type Thresholds struct {
	Warning  time.Duration
	Critical time.Duration
}

// Normalize replaces non-positive values with the documented defaults and
// clamps critical to warning. An empty Thresholds therefore means 30d/7d.
func (t Thresholds) Normalize() Thresholds {
	if t.Warning <= 0 {
		t.Warning = DefaultWarning
	}
	if t.Critical <= 0 {
		t.Critical = DefaultCritical
	}
	if t.Critical > t.Warning {
		t.Critical = t.Warning
	}
	return t
}

// Evaluate derives the dashboard state and whole days left for one
// certificate. revoked wins over expired; an active certificate whose NotAfter
// is not after now is expired; otherwise the remaining whole days decide
// critical/warning/ok. DaysLeft is clamped at zero for expired certificates.
func Evaluate(status model.CertificateStatus, notAfter, now time.Time, thresholds Thresholds) (state string, daysLeft int) {
	thresholds = thresholds.Normalize()
	if status == model.CertificateRevoked {
		return StateRevoked, DaysLeft(notAfter, now)
	}
	if status == model.CertificateExpired {
		return StateExpired, DaysLeft(notAfter, now)
	}
	if !notAfter.IsZero() && !notAfter.After(now) {
		return StateExpired, 0
	}
	left := DaysLeft(notAfter, now)
	criticalDays := int(math.Ceil(thresholds.Critical.Hours() / 24))
	warningDays := int(math.Ceil(thresholds.Warning.Hours() / 24))
	switch {
	case left <= criticalDays:
		return StateCritical, left
	case left <= warningDays:
		return StateWarning, left
	default:
		return StateOK, left
	}
}

// DaysLeft returns whole days remaining, rounded up and clamped at zero.
func DaysLeft(notAfter, now time.Time) int {
	if notAfter.IsZero() {
		return 0
	}
	days := int(math.Ceil(notAfter.Sub(now).Hours() / 24))
	if days < 0 {
		return 0
	}
	return days
}

// SecondsLeft returns the exact seconds until NotAfter. It is negative once
// the certificate has expired so Prometheus expiry rules can catch it.
func SecondsLeft(notAfter, now time.Time) float64 {
	if notAfter.IsZero() {
		return 0
	}
	return notAfter.Sub(now).Seconds()
}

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
	data          DataSource
	now           func() time.Time
	thresholds    Thresholds
	redactDomains bool
}

// NewService constructs a dashboard builder.
func NewService(data DataSource) *Service {
	return &Service{
		data:       data,
		now:        time.Now,
		thresholds: Thresholds{Warning: DefaultWarning, Critical: DefaultCritical},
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
	s.thresholds = Thresholds{Warning: warning, Critical: critical}.Normalize()
}

// SetRedactDomains enables privacy redaction for published snapshots. When
// enabled, every certificate primary_domain and names entry becomes a stable
// "sha256:" + 16 hex character digest of the trimmed lower-case domain. The
// same input always produces the same hash so rows remain correlatable across
// refreshes, while the plaintext domain never appears in status.json or the
// admin publish response.
func (s *Service) SetRedactDomains(enabled bool) {
	if s == nil {
		return
	}
	s.redactDomains = enabled
}

// RedactDomain returns the stable redacted representation of one domain.
// Empty or whitespace-only input is returned as-is so missing fields stay
// distinguishable from real hashed domains.
func RedactDomain(domain string) string {
	normalized := strings.ToLower(strings.TrimSpace(domain))
	if normalized == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalized))
	return "sha256:" + hex.EncodeToString(sum[:])[:16]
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
		state, days := Evaluate(cert.Status, cert.NotAfter, now, s.thresholds)
		row := protocol.CertRow{
			ID:             cert.ID,
			PrimaryDomain:  cert.PrimaryDomain,
			Names:          append([]string(nil), certNames...),
			Issuer:         cert.Issuer,
			NotAfter:       cert.NotAfter.UTC(),
			DaysLeft:       days,
			State:          state,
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
		if s.redactDomains {
			row.PrimaryDomain = RedactDomain(row.PrimaryDomain)
			for i := range row.Names {
				row.Names[i] = RedactDomain(row.Names[i])
			}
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
