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

// ListAudit returns audit entries newest first.
func (s *SQLiteStore) ListAudit(ctx context.Context, filter AuditFilter) ([]*model.AuditEntry, error) {
	limit := filter.Limit
	switch {
	case limit <= 0:
		limit = 100
	case limit > 1000:
		limit = 1000
	}
	query := `SELECT ` + auditColumns + ` FROM audit_log`
	conditions := make([]string, 0, 6)
	args := make([]any, 0, 7)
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
	if len(conditions) > 0 {
		// #nosec G202 -- fragment is built from internal constants and values are bound
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY at DESC, id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list audit: %w", err)
	}
	return collectRows(rows, scanAudit)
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
