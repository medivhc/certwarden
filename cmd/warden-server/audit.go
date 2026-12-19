package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

// runAuditUI reads the append-only admin audit log directly from SQLite. It
// intentionally does not require a running serve process so on-call engineers
// can inspect a stopped or restored host.
func runAuditUI(ui *cliui.UI, args []string) error {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "export":
			return runAuditExportUI(ui, args[1:])
		case "prune":
			return runAuditPruneUI(ui, args[1:])
		default:
			return usageErrHint("run '"+prog+" help audit' for audit export and prune", "audit: unknown subcommand %q", args[0])
		}
	}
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

type auditExportReport struct {
	Database string `json:"database"`
	Out      string `json:"out"`
	Format   string `json:"format"`
	Count    int    `json:"count"`
	Bytes    int64  `json:"bytes"`
	SHA256   string `json:"sha256"`
	Since    string `json:"since,omitempty"`
	Until    string `json:"until,omitempty"`
}

// runAuditExportUI writes matching audit entries as JSON Lines in chronological
// order. The archive is written to a temporary file in the destination
// directory and atomically renamed into place, so a partial export never
// replaces a previous archive.
func runAuditExportUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "audit export")
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "explicit database path (default: <data-dir>/certwarden.db)")
	outPath := fs.String("out", "", "destination file for the JSON Lines archive (required)")
	since := fs.String("since", "", "lower bound: duration before now, RFC3339 timestamp, or 'all' (default all)")
	until := fs.String("until", "", "exclusive upper bound: duration before now or an RFC3339 timestamp")
	action := fs.String("action", "", "only entries with this action (for example agent.create)")
	actor := fs.String("actor", "", "only entries written by this actor")
	target := fs.String("target", "", "only entries for this target id")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("audit export", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("audit export", fs.Args())
	}
	out := strings.TrimSpace(*outPath)
	if out == "" {
		return usageErrHint("run '"+prog+" help audit' for flags and examples", "audit export: --out is required")
	}
	now := time.Now().UTC()
	sinceTime, err := parseAuditBound(*since, now)
	if err != nil {
		return usageErrHint("use a duration such as 24h/7d, an RFC3339 timestamp, or leave --since empty", "audit export: invalid --since: %v", err)
	}
	untilTime, err := parseAuditBound(*until, now)
	if err != nil {
		return usageErrHint("use a duration such as 1h, an RFC3339 timestamp, or leave --until empty", "audit export: invalid --until: %v", err)
	}
	if !sinceTime.IsZero() && !untilTime.IsZero() && !sinceTime.Before(untilTime) {
		return usageErrHint("--since must be earlier than --until", "audit export: empty time range")
	}
	path := strings.TrimSpace(*dbPath)
	if path == "" {
		path = filepath.Join(*dataDir, "certwarden.db")
	}
	if path != ":memory:" {
		if _, err := os.Stat(path); err != nil {
			return withHint(fmt.Errorf("audit export: database %s: %w", path, err),
				"run migrate or serve once to create the database, or pass --data-dir/--db")
		}
	}
	st, err := store.Open(path)
	if err != nil {
		return withHint(err, "check that the data directory is readable by this user")
	}
	defer func() { _ = st.Close() }()

	dir := filepath.Dir(out)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return withHint(fmt.Errorf("audit export: create %s: %w", dir, err), "check that --out's parent directory is writable")
	}
	tmp, err := os.CreateTemp(dir, ".audit-export-*.jsonl")
	if err != nil {
		return withHint(fmt.Errorf("audit export: create temporary file: %w", err), "check that --out's parent directory is writable")
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("audit export: set permissions: %w", err)
	}
	hasher := sha256.New()
	counter := &countingWriter{}
	writer := io.MultiWriter(tmp, hasher, counter)
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	count := 0
	filter := store.AuditFilter{
		Since:  sinceTime,
		Until:  untilTime,
		Actor:  strings.TrimSpace(*actor),
		Action: strings.TrimSpace(*action),
		Target: strings.TrimSpace(*target),
	}
	if err := st.ExportAudit(context.Background(), filter, func(entry *model.AuditEntry) error {
		if err := encoder.Encode(entry); err != nil {
			return err
		}
		count++
		return nil
	}); err != nil {
		_ = tmp.Close()
		return withHint(fmt.Errorf("audit export: %w", err), "the database may be from an older schema; run migrate to upgrade it")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("audit export: sync archive: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("audit export: close archive: %w", err)
	}
	if err := os.Rename(tmpName, out); err != nil {
		return withHint(fmt.Errorf("audit export: install %s: %w", out, err), "check that --out is writable and on a supported filesystem")
	}
	cleanup = false
	report := auditExportReport{
		Database: path,
		Out:      out,
		Format:   "jsonl",
		Count:    count,
		Bytes:    counter.n,
		SHA256:   hex.EncodeToString(hasher.Sum(nil)),
		Since:    formatAuditBound(sinceTime),
		Until:    formatAuditBound(untilTime),
	}
	if *jsonOut {
		return writeJSON(ui.Out, report)
	}
	ui.Printf("audit export: %d %s written to %s\n", report.Count, cliui.Plural(report.Count, "entry", "entries"), report.Out)
	ui.Printf("  format: %s  bytes: %d  sha256: %s\n", report.Format, report.Bytes, report.SHA256)
	if count == 0 {
		ui.Notef("no audit entries matched the filters; wrote an empty archive")
	}
	return nil
}

type countingWriter struct {
	n int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}

type auditPruneReport struct {
	Database  string `json:"database"`
	DryRun    bool   `json:"dry_run"`
	Before    string `json:"before"`
	OlderThan string `json:"older_than"`
	Matched   int    `json:"matched"`
	Deleted   int    `json:"deleted"`
}

// runAuditPruneUI removes audit entries older than --older-than. Dry-run is the
// default; --apply is required before any row is deleted.
func runAuditPruneUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "audit prune")
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "explicit database path (default: <data-dir>/certwarden.db)")
	olderThan := fs.String("older-than", "", "delete entries older than this duration (for example 90d, 720h) or RFC3339 timestamp (required)")
	apply := fs.Bool("apply", false, "delete matching entries; without this flag prune only reports")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("audit prune", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("audit prune", fs.Args())
	}
	raw := strings.TrimSpace(*olderThan)
	if raw == "" {
		return usageErrHint("pass --older-than 90d (or an RFC3339 timestamp)", "audit prune: --older-than is required")
	}
	now := time.Now().UTC()
	cutoff, err := parseAuditRetention(raw, now)
	if err != nil {
		return usageErrHint("use a positive duration such as 90d/720h or a past RFC3339 timestamp", "audit prune: invalid --older-than: %v", err)
	}
	path := strings.TrimSpace(*dbPath)
	if path == "" {
		path = filepath.Join(*dataDir, "certwarden.db")
	}
	if path != ":memory:" {
		if _, err := os.Stat(path); err != nil {
			return withHint(fmt.Errorf("audit prune: database %s: %w", path, err),
				"run migrate or serve once to create the database, or pass --data-dir/--db")
		}
	}
	st, err := store.Open(path)
	if err != nil {
		return withHint(err, "check that the data directory is readable by this user")
	}
	defer func() { _ = st.Close() }()

	matched, err := st.CountAuditBefore(context.Background(), cutoff)
	if err != nil {
		return withHint(fmt.Errorf("audit prune: %w", err), "the database may be from an older schema; run migrate to upgrade it")
	}
	report := auditPruneReport{
		Database:  path,
		DryRun:    !*apply,
		Before:    formatAuditBound(cutoff),
		OlderThan: raw,
		Matched:   matched,
	}
	if *apply {
		deleted, err := st.PruneAudit(context.Background(), cutoff)
		if err != nil {
			return withHint(fmt.Errorf("audit prune: %w", err),
				"check that the database is writable and no other process holds an exclusive lock")
		}
		report.Deleted = deleted
	}
	if *jsonOut {
		return writeJSON(ui.Out, report)
	}
	if report.DryRun {
		ui.Printf("audit prune: dry-run would remove %d %s older than %s\n",
			report.Matched, cliui.Plural(report.Matched, "entry", "entries"), report.Before)
		ui.Printf("  database: %s\n", report.Database)
		ui.Printf("  no rows deleted; pass --apply to prune\n")
		return nil
	}
	ui.Printf("audit prune: removed %d %s older than %s\n",
		report.Deleted, cliui.Plural(report.Deleted, "entry", "entries"), report.Before)
	ui.Printf("  database: %s\n", report.Database)
	return nil
}

// parseAuditRetention turns --older-than into an exclusive cutoff. Durations
// (including the d suffix) are relative to now; timestamps must be in the past.
// Zero, negative, "all", and future cutoffs are rejected to prevent accidental
// truncation of the live audit window.
func parseAuditRetention(raw string, now time.Time) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, fmt.Errorf("value is required")
	}
	if strings.EqualFold(raw, "all") {
		return time.Time{}, fmt.Errorf("'all' is not a finite retention window")
	}
	if days, ok := parseAuditDays(raw); ok {
		if days <= 0 {
			return time.Time{}, fmt.Errorf("duration must be positive")
		}
		return now.Add(-days), nil
	}
	if duration, err := time.ParseDuration(raw); err == nil {
		if duration <= 0 {
			return time.Time{}, fmt.Errorf("duration must be positive")
		}
		return now.Add(-duration), nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			parsed = parsed.UTC()
			if !parsed.Before(now) {
				return time.Time{}, fmt.Errorf("timestamp must be in the past")
			}
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a positive duration or past RFC3339 timestamp", raw)
}
