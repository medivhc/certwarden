package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/medivhc/certwarden/internal/model"
)

const renewalColumns = `id, certificate_id, trigger, status, scheduled_at, started_at, finished_at, error, created_at`

// Ping verifies that the database is reachable.
func (s *SQLiteStore) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return ErrClosed
	}
	var one int
	if err := s.db.QueryRowContext(ctx, `SELECT 1`).Scan(&one); err != nil {
		return fmt.Errorf("store: ping: %w", err)
	}
	return nil
}

// CreateRenewal inserts a scheduled renewal. The partial unique index on
// active renewals makes concurrent scheduling safe: callers receive
// ErrConflict when another renewal is already active for the certificate.
func (s *SQLiteStore) CreateRenewal(ctx context.Context, r *model.Renewal) error {
	if r == nil || r.CertificateID == "" {
		return invalidf("store: renewal requires a certificate id")
	}
	if r.ID == "" {
		r.ID = newID("ren_")
	}
	if r.Status == "" {
		r.Status = model.RenewalScheduled
	}
	switch r.Status {
	case model.RenewalScheduled, model.RenewalRunning, model.RenewalSucceeded, model.RenewalFailed, model.RenewalSkipped:
	default:
		return invalidf("store: invalid renewal status %q", r.Status)
	}
	switch r.Trigger {
	case model.RenewalTriggerScheduler, model.RenewalTriggerAgent, model.RenewalTriggerManual, model.RenewalTriggerARI:
	default:
		return invalidf("store: invalid renewal trigger %q", r.Trigger)
	}
	now := time.Now().UTC()
	if r.ScheduledAt.IsZero() {
		r.ScheduledAt = now
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO renewals
		(id, certificate_id, trigger, status, scheduled_at, started_at, finished_at, error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.CertificateID, r.Trigger, r.Status, formatTime(r.ScheduledAt),
		nullTime(r.StartedAt), nullTime(r.FinishedAt), r.Error, formatTime(r.CreatedAt))
	return mapErr(err)
}

// UpdateRenewal persists status, timing, and error changes.
func (s *SQLiteStore) UpdateRenewal(ctx context.Context, r *model.Renewal) error {
	if r == nil || r.ID == "" {
		return invalidf("store: renewal update requires an id")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE renewals
		SET trigger = ?, status = ?, scheduled_at = ?, started_at = ?, finished_at = ?, error = ?
		WHERE id = ?`,
		r.Trigger, r.Status, formatTime(r.ScheduledAt), nullTime(r.StartedAt),
		nullTime(r.FinishedAt), r.Error, r.ID)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetRenewal loads one renewal by id.
func (s *SQLiteStore) GetRenewal(ctx context.Context, id string) (*model.Renewal, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+renewalColumns+` FROM renewals WHERE id = ?`, id)
	return scanRenewal(row)
}

// GetActiveRenewal returns the scheduled/running renewal for a certificate, if
// one exists. It is the authoritative deduplication check used by the
// scheduler.
func (s *SQLiteStore) GetActiveRenewal(ctx context.Context, certID string) (*model.Renewal, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+renewalColumns+` FROM renewals
		WHERE certificate_id = ? AND status IN ('scheduled','running')
		ORDER BY created_at DESC LIMIT 1`, certID)
	return scanRenewal(row)
}

// ListDueRenewals returns scheduled renewals whose scheduled_at has passed.
func (s *SQLiteStore) ListDueRenewals(ctx context.Context, before time.Time, limit int) ([]*model.Renewal, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+renewalColumns+` FROM renewals
		WHERE status = 'scheduled' AND scheduled_at <= ?
		ORDER BY scheduled_at ASC LIMIT ?`, formatTime(before), limit)
	if err != nil {
		return nil, fmt.Errorf("store: list due renewals: %w", err)
	}
	return collectRows(rows, scanRenewal)
}

// ListRenewals returns renewal history for one certificate (or all
// certificates when certID is empty), newest first.
func (s *SQLiteStore) ListRenewals(ctx context.Context, certID string) ([]*model.Renewal, error) {
	query := `SELECT ` + renewalColumns + ` FROM renewals`
	args := []any{}
	if certID != "" {
		query += ` WHERE certificate_id = ?`
		args = append(args, certID)
	}
	query += ` ORDER BY created_at DESC, id DESC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list renewals: %w", err)
	}
	return collectRows(rows, scanRenewal)
}

func scanRenewal(scanner interface{ Scan(...any) error }) (*model.Renewal, error) {
	var r model.Renewal
	var trigger, status, scheduled, created string
	var started, finished sql.NullString
	if err := scanner.Scan(&r.ID, &r.CertificateID, &trigger, &status, &scheduled, &started, &finished, &r.Error, &created); err != nil {
		return nil, mapErr(err)
	}
	r.Trigger = model.RenewalTrigger(trigger)
	r.Status = model.RenewalStatus(status)
	var err error
	if r.ScheduledAt, err = parseTime(scheduled); err != nil {
		return nil, err
	}
	if r.StartedAt, err = nullableTime(started); err != nil {
		return nil, err
	}
	if r.FinishedAt, err = nullableTime(finished); err != nil {
		return nil, err
	}
	if r.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	return &r, nil
}

// ListCertificates returns every logical certificate, ordered by expiry.
func (s *SQLiteStore) ListCertificates(ctx context.Context) ([]*model.Certificate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+certificateColumns+` FROM certificates ORDER BY not_after ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list certificates: %w", err)
	}
	return collectRows(rows, scanCertificate)
}

// ListCertificateExpiry returns the minimal projection used by the dashboard
// and telemetry inventory: identity, primary domain, expiry, lifecycle status,
// current version, and fingerprint. It avoids loading certificate PEM, issuer,
// and timestamps that the gauges do not need.
func (s *SQLiteStore) ListCertificateExpiry(ctx context.Context) ([]*model.Certificate, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, primary_domain, not_after, status, current_version, fingerprint_sha256
		 FROM certificates ORDER BY not_after ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list certificate expiry: %w", err)
	}
	defer rows.Close()
	var out []*model.Certificate
	for rows.Next() {
		var c model.Certificate
		var notAfter, status string
		if err := rows.Scan(&c.ID, &c.PrimaryDomain, &notAfter, &status,
			&c.CurrentVersion, &c.FingerprintSHA256); err != nil {
			return nil, fmt.Errorf("store: scan certificate expiry: %w", err)
		}
		c.Status = model.CertificateStatus(status)
		if c.NotAfter, err = parseTime(notAfter); err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list certificate expiry: %w", err)
	}
	return out, nil
}

// CertificateStatusCounts returns logical certificate counts by lifecycle
// status. Unlike ListCertificates it does not load certificate rows, so serve
// can refresh the inventory gauge cheaply even at 100k certificates.
func (s *SQLiteStore) CertificateStatusCounts(ctx context.Context) (map[string]int, error) {
	counts := map[string]int{
		string(model.CertificateActive):  0,
		string(model.CertificateRevoked): 0,
		string(model.CertificateExpired): 0,
	}
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM certificates GROUP BY status`)
	if err != nil {
		return nil, fmt.Errorf("store: count certificates: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var total int
		if err := rows.Scan(&status, &total); err != nil {
			return nil, fmt.Errorf("store: scan certificate count: %w", err)
		}
		counts[status] = total
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: count certificates: %w", err)
	}
	return counts, nil
}

// ListAgents returns all registered agents, ordered by name.
func (s *SQLiteStore) ListAgents(ctx context.Context) ([]*model.Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+agentColumns+` FROM agents ORDER BY name ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list agents: %w", err)
	}
	return collectRows(rows, scanAgent)
}

// ListReports returns agent installation reports for one certificate (or all
// certificates when certID is empty), newest first.
func (s *SQLiteStore) ListReports(ctx context.Context, certID string) ([]*model.AgentReport, error) {
	query := `SELECT agent_id, certificate_id, version, fingerprint_sha256, installed_at, last_seen_at, reload_status, reload_error
		FROM agent_cert_reports`
	args := []any{}
	if certID != "" {
		query += ` WHERE certificate_id = ?`
		args = append(args, certID)
	}
	query += ` ORDER BY last_seen_at DESC, agent_id ASC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list reports: %w", err)
	}
	return collectRows(rows, func(scanner interface{ Scan(...any) error }) (*model.AgentReport, error) {
		var r model.AgentReport
		var installed, lastSeen string
		if err := scanner.Scan(&r.AgentID, &r.CertificateID, &r.Version, &r.FingerprintSHA256,
			&installed, &lastSeen, &r.ReloadStatus, &r.ReloadError); err != nil {
			return nil, mapErr(err)
		}
		var err error
		if r.InstalledAt, err = parseTime(installed); err != nil {
			return nil, err
		}
		if r.LastSeenAt, err = parseTime(lastSeen); err != nil {
			return nil, err
		}
		return &r, nil
	})
}
