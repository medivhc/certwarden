package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/model"
)

const auditColumns = `id, at, actor, action, target, detail_json, request_id`

// RecordAudit appends one administrative audit entry. The table is append-only:
// callers never update or delete rows. At defaults to the current UTC time and
// DetailJSON defaults to an empty JSON object.
func (s *SQLiteStore) RecordAudit(ctx context.Context, e *model.AuditEntry) error {
	if e == nil {
		return invalidf("store: nil audit entry")
	}
	if strings.TrimSpace(e.Action) == "" {
		return invalidf("store: audit action is required")
	}
	at := e.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	e.At = at.UTC()
	detail := strings.TrimSpace(e.DetailJSON)
	if detail == "" {
		detail = "{}"
	}
	e.DetailJSON = detail
	res, err := s.db.ExecContext(ctx, `INSERT INTO audit_log(at, actor, action, target, detail_json, request_id)
		VALUES(?, ?, ?, ?, ?, ?)`,
		formatTime(e.At), e.Actor, e.Action, e.Target, e.DetailJSON, e.RequestID)
	if err != nil {
		return fmt.Errorf("store: record audit: %w", err)
	}
	if id, err := res.LastInsertId(); err == nil {
		e.ID = id
	}
	return nil
}

// auditWhere translates the shared filter into a WHERE clause and bound args.
// Limit is deliberately ignored: callers control ordering and paging.
func auditWhere(filter AuditFilter) (string, []any) {
	conditions := make([]string, 0, 5)
	args := make([]any, 0, 5)
	if !filter.Since.IsZero() {
		conditions = append(conditions, "at >= ?")
		args = append(args, formatTime(filter.Since))
	}
	if !filter.Until.IsZero() {
		conditions = append(conditions, "at < ?")
		args = append(args, formatTime(filter.Until))
	}
	if filter.Actor != "" {
		conditions = append(conditions, "actor = ?")
		args = append(args, filter.Actor)
	}
	if filter.Action != "" {
		conditions = append(conditions, "action = ?")
		args = append(args, filter.Action)
	}
	if filter.Target != "" {
		conditions = append(conditions, "target = ?")
		args = append(args, filter.Target)
	}
	if len(conditions) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conditions, " AND "), args
}

// ListAudit returns audit entries newest first.
func (s *SQLiteStore) ListAudit(ctx context.Context, filter AuditFilter) ([]*model.AuditEntry, error) {
	limit := filter.Limit
	switch {
	case limit <= 0:
		limit = 100
	case limit > 1000:
		limit = 1000
	}
	where, args := auditWhere(filter)
	query := `SELECT ` + auditColumns + ` FROM audit_log` + where +
		` ORDER BY at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list audit: %w", err)
	}
	return collectRows(rows, scanAudit)
}

// ExportAudit streams every entry matching filter in chronological order
// (oldest first). The filter limit is ignored so operators can use the same
// filters for inspection and archival. Returning an error from fn stops the
// export and is returned unchanged.
func (s *SQLiteStore) ExportAudit(ctx context.Context, filter AuditFilter, fn func(*model.AuditEntry) error) error {
	where, args := auditWhere(filter)
	query := `SELECT ` + auditColumns + ` FROM audit_log` + where +
		` ORDER BY at ASC, id ASC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("store: export audit: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		entry, err := scanAudit(rows)
		if err != nil {
			return err
		}
		if err := fn(entry); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: export audit: %w", err)
	}
	return nil
}

// CountAuditBefore reports how many audit entries predate cutoff. The cutoff
// itself is preserved, matching PruneAudit's exclusive boundary.
func (s *SQLiteStore) CountAuditBefore(ctx context.Context, cutoff time.Time) (int, error) {
	if cutoff.IsZero() {
		return 0, invalidf("store: audit cutoff is required")
	}
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_log WHERE at < ?`, formatTime(cutoff)).Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count audit: %w", err)
	}
	return count, nil
}

// PruneAudit permanently removes audit entries older than cutoff and returns
// the number of deleted rows. Entries at cutoff are kept. The audit table is
// append-only at runtime, so pruning is an explicit operator action.
func (s *SQLiteStore) PruneAudit(ctx context.Context, cutoff time.Time) (int, error) {
	if cutoff.IsZero() {
		return 0, invalidf("store: audit cutoff is required")
	}
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM audit_log WHERE at < ?`, formatTime(cutoff))
	if err != nil {
		return 0, fmt.Errorf("store: prune audit: %w", err)
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: prune audit rows: %w", err)
	}
	return int(deleted), nil
}

func scanAudit(scanner interface{ Scan(...any) error }) (*model.AuditEntry, error) {
	var e model.AuditEntry
	var at string
	if err := scanner.Scan(&e.ID, &at, &e.Actor, &e.Action, &e.Target, &e.DetailJSON, &e.RequestID); err != nil {
		return nil, mapErr(err)
	}
	parsed, err := parseTime(at)
	if err != nil {
		return nil, err
	}
	e.At = parsed
	return &e, nil
}
