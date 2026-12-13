package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

func runAudit(args []string) error {
	return runAuditUI(defaultUI(), args)
}

// runAuditUI reads the append-only admin audit log directly from SQLite. It
// intentionally does not require a running serve process so on-call engineers
// can inspect a stopped or restored host.
func runAuditUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "audit")
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "explicit database path (default: <data-dir>/certwarden.db)")
	since := fs.String("since", "24h", "lookback duration (for example 24h or 7d), an RFC3339 timestamp, or 'all'")
	until := fs.String("until", "", "exclusive upper bound: duration before now or an RFC3339 timestamp")
	action := fs.String("action", "", "only entries with this action (for example agent.create)")
	actor := fs.String("actor", "", "only entries written by this actor")
	target := fs.String("target", "", "only entries for this target id")
	limit := fs.Int("limit", 100, "maximum entries to return (1-1000)")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("audit", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("audit", fs.Args())
	}
	if *limit < 1 || *limit > 1000 {
		return usageErrHint("run '"+prog+" help audit' for the accepted range", "audit: --limit must be between 1 and 1000")
	}
	now := time.Now().UTC()
	sinceTime, err := parseAuditBound(*since, now)
	if err != nil {
		return usageErrHint("use a duration such as 24h/7d, an RFC3339 timestamp, or 'all'", "audit: invalid --since: %v", err)
	}
	untilTime, err := parseAuditBound(*until, now)
	if err != nil {
		return usageErrHint("use a duration such as 1h, an RFC3339 timestamp, or leave --until empty", "audit: invalid --until: %v", err)
	}
	if !sinceTime.IsZero() && !untilTime.IsZero() && !sinceTime.Before(untilTime) {
		return usageErrHint("--since must be earlier than --until", "audit: empty time range")
	}
	path := strings.TrimSpace(*dbPath)
	if path == "" {
		path = filepath.Join(*dataDir, "certwarden.db")
	}
	if path != ":memory:" {
		if _, err := os.Stat(path); err != nil {
			return withHint(fmt.Errorf("audit: database %s: %w", path, err),
				"run migrate or serve once to create the database, or pass --data-dir/--db")
		}
	}
	st, err := store.Open(path)
	if err != nil {
		return withHint(err, "check that the data directory is readable by this user")
	}
	defer func() { _ = st.Close() }()
	filter := store.AuditFilter{
		Since:  sinceTime,
		Until:  untilTime,
		Actor:  strings.TrimSpace(*actor),
		Action: strings.TrimSpace(*action),
		Target: strings.TrimSpace(*target),
		Limit:  *limit,
	}
	entries, err := st.ListAudit(context.Background(), filter)
	if err != nil {
		return withHint(err, "the database may be from an older schema; run migrate to upgrade it")
	}
	if entries == nil {
		// Keep the JSON/OpenAPI `entries` contract as an array even when the
		// store returns no rows.
		entries = []*model.AuditEntry{}
	}
	if *jsonOut {
		return writeJSON(ui.Out, auditReport{
			Database: path,
			Since:    formatAuditBound(sinceTime),
			Until:    formatAuditBound(untilTime),
			Count:    len(entries),
			Entries:  entries,
		})
	}
	printAuditReport(ui, entries, filter, path)
	return nil
}

type auditReport struct {
	Database string              `json:"database"`
	Since    string              `json:"since,omitempty"`
	Until    string              `json:"until,omitempty"`
	Count    int                 `json:"count"`
	Entries  []*model.AuditEntry `json:"entries"`
}

func printAuditReport(ui *cliui.UI, entries []*model.AuditEntry, filter store.AuditFilter, path string) {
	ui.Printf("audit log: %d %s\n", len(entries), cliui.Plural(len(entries), "entry", "entries"))
	ui.Printf("  database: %s\n", path)
	if !filter.Since.IsZero() {
		ui.Printf("  since: %s\n", filter.Since.UTC().Format(time.RFC3339))
	}
	if !filter.Until.IsZero() {
		ui.Printf("  until: %s\n", filter.Until.UTC().Format(time.RFC3339))
	}
	for _, entry := range entries {
		requestID := ""
		if entry.RequestID != "" {
			requestID = " request=" + entry.RequestID
		}
		ui.Printf("  %s  %-12s %-24s %s%s\n",
			entry.At.UTC().Format(time.RFC3339), entry.Actor, entry.Action, entry.Target, requestID)
		if detail := strings.TrimSpace(entry.DetailJSON); detail != "" && detail != "{}" {
			ui.Printf("    detail: %s\n", clipAuditDetail(detail))
		}
	}
	if len(entries) == 0 {
		ui.Notef("no audit entries matched the filters")
	}
}

func clipAuditDetail(detail string) string {
	const max = 240
	if len(detail) <= max {
		return detail
	}
	return detail[:max] + "..."
}

// parseAuditBound accepts an empty value, "all", a lookback duration, or an
// RFC3339 timestamp. Durations are relative to now and support a day suffix.
func parseAuditBound(raw string, now time.Time) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "all") {
		return time.Time{}, nil
	}
	if days, ok := parseAuditDays(raw); ok {
		return now.Add(-days), nil
	}
	if duration, err := time.ParseDuration(raw); err == nil {
		if duration < 0 {
			return time.Time{}, fmt.Errorf("duration must not be negative")
		}
		return now.Add(-duration), nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a duration or RFC3339 timestamp", raw)
}

func parseAuditDays(raw string) (time.Duration, bool) {
	if !strings.HasSuffix(raw, "d") {
		return 0, false
	}
	value := strings.TrimSuffix(raw, "d")
	days, err := strconv.Atoi(value)
	if err != nil || days < 0 {
		return 0, false
	}
	return time.Duration(days) * 24 * time.Hour, true
}

func formatAuditBound(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
