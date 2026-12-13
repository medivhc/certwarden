package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/store"
)

// runAlerts manages the durable alert lifecycle. It reads and writes the same
// SQLite database as serve, so acknowledgements and silences take effect on a
// running server without a restart.
func runAlertsUI(ui *cliui.UI, args []string) error {
	if len(args) == 0 {
		ui.RenderCommand(serverCommandHelp("alerts", nil))
		return usageErrHint("run '"+prog+" help alerts' for subcommands", "alerts: missing subcommand")
	}
	switch args[0] {
	case "list":
		return runAlertsList(ui, args[1:])
	case "ack":
		return runAlertsAck(ui, args[1:])
	case "silence":
		return runAlertsSilence(ui, args[1:])
	case "silences":
		return runAlertsSilences(ui, args[1:])
	case "unsilence":
		return runAlertsUnsilence(ui, args[1:])
	case "resolve":
		return runAlertsResolve(ui, args[1:])
	case "help", "-h", "--help":
		ui.RenderCommand(serverCommandHelp("alerts", nil))
		return nil
	default:
		return usageErrHint("run '"+prog+" help alerts' for subcommands", "alerts: unknown subcommand %q", args[0])
	}
}

type alertStoreFlags struct {
	dataDir *string
	dbPath  *string
	jsonOut *bool
}

func bindAlertStoreFlags(fs *flag.FlagSet, flags *alertStoreFlags) {
	flags.dataDir = fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	flags.dbPath = fs.String("db", "", "explicit database path (default: <data-dir>/certwarden.db)")
	flags.jsonOut = fs.Bool("json", false, "write a machine-readable JSON report")
}

func (f alertStoreFlags) json() bool { return f.jsonOut != nil && *f.jsonOut }

func (f alertStoreFlags) open() (*store.SQLiteStore, string, error) {
	path := strings.TrimSpace(*f.dbPath)
	if path == "" {
		path = filepath.Join(*f.dataDir, "certwarden.db")
	}
	if path != ":memory:" {
		if _, err := os.Stat(path); err != nil {
			return nil, path, withHint(fmt.Errorf("alerts: database %s: %w", path, err),
				"run migrate or serve once to create the database, or pass --data-dir/--db")
		}
	}
	st, err := store.Open(path)
	if err != nil {
		return nil, path, withHint(err, "check that the data directory is readable by this user")
	}
	if err := st.Migrate(context.Background()); err != nil {
		_ = st.Close()
		return nil, path, withHint(err, "the database may be from an older schema; run migrate to upgrade it")
	}
	return st, path, nil
}

type alertFilterFlags struct {
	key      *string
	typ      *string
	cert     *string
	rule     *string
	domain   *string
	severity *string
}

func bindAlertFilters(fs *flag.FlagSet, filter *alertFilterFlags) {
	filter.key = fs.String("key", "", "exact alert key")
	filter.typ = fs.String("type", "", "event type, for example certificate.expiring")
	filter.cert = fs.String("certificate", "", "certificate id")
	filter.rule = fs.String("rule", "", "expiry rule name")
	filter.domain = fs.String("domain", "", "primary domain")
	filter.severity = fs.String("severity", "", "severity: info, warning, or critical")
}

func (f alertFilterFlags) match() alerts.Match {
	return alerts.Match{
		Key:           decodeAlertKey(*f.key),
		Type:          strings.TrimSpace(*f.typ),
		CertificateID: strings.TrimSpace(*f.cert),
		Rule:          strings.TrimSpace(*f.rule),
		PrimaryDomain: strings.TrimSpace(*f.domain),
		Severity:      strings.TrimSpace(*f.severity),
	}
}

// decodeAlertKey accepts the escaped form printed by `alerts list`
// (`certificate.expiring\x00cert_...\x0030d`). Alert keys use NUL separators,
// and argv strings cannot carry a raw NUL byte, so a copy-pasted key must be
// unescaped here before it can match a stored record. Both `\x00` and the JSON
// spelling `\u0000` are accepted; a key without separators is left untouched.
func decodeAlertKey(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.ReplaceAll(raw, `\x00`, "\x00")
	raw = strings.ReplaceAll(raw, `\u0000`, "\x00")
	return raw
}

// encodeAlertKey renders an alert key for terminal output. Raw NUL bytes are
// invisible in a terminal and get stripped by shell command substitution, so
// print the escaped form instead and let decodeAlertKey reverse it.
func encodeAlertKey(key string) string {
	return strings.ReplaceAll(key, "\x00", `\x00`)
}

func runAlertsList(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "alerts")
	var storeFlags alertStoreFlags
	var filter alertFilterFlags
	bindAlertStoreFlags(fs, &storeFlags)
	bindAlertFilters(fs, &filter)
	status := fs.String("status", "", "only alerts in this state: firing, acknowledged, or resolved")
	limit := fs.Int("limit", 200, "maximum alerts to return (1-2000)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("alerts", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("alerts list", fs.Args())
	}
	if *limit < 1 || *limit > 2000 {
		return usageErrHint("run '"+prog+" help alerts' for the accepted range", "alerts list: --limit must be between 1 and 2000")
	}
	statusValue := strings.ToLower(strings.TrimSpace(*status))
	switch statusValue {
	case "", alerts.StatusFiring, alerts.StatusAcknowledged, alerts.StatusResolved:
	default:
		return usageErrHint("use firing, acknowledged, or resolved", "alerts list: invalid --status %q", *status)
	}
	st, path, err := storeFlags.open()
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	lifecycle, err := alerts.NewLifecycle(st, nil, alerts.LifecycleConfig{})
	if err != nil {
		return err
	}
	ctx := context.Background()
	records, err := lifecycle.Alerts(ctx, filter.match())
	if err != nil {
		return err
	}
	filtered := records[:0]
	for _, record := range records {
		if statusValue != "" && record.Status != statusValue {
			continue
		}
		filtered = append(filtered, record)
		if len(filtered) >= *limit {
			break
		}
	}
	if storeFlags.json() {
		return writeJSON(ui.Out, struct {
			Database string         `json:"database"`
			Count    int            `json:"count"`
			Alerts   []alerts.Alert `json:"alerts"`
		}{Database: path, Count: len(filtered), Alerts: filtered})
	}
	ui.Printf("alerts: %d %s\n", len(filtered), cliui.Plural(len(filtered), "record", "records"))
	ui.Printf("  database: %s\n", path)
	for _, record := range filtered {
		ui.Printf("  %-12s %-26s %-12s rule=%-12s %s\n",
			record.Status, record.Type, record.Severity, dash(record.Rule), record.CertificateID)
		if record.PrimaryDomain != "" {
			ui.Printf("    domain: %s\n", record.PrimaryDomain)
		}
		ui.Printf("    key: %s\n", encodeAlertKey(record.Key))
		ui.Printf("    seen: first=%s last=%s notified=%d\n",
			record.FirstSeenAt.UTC().Format(time.RFC3339),
			record.LastSeenAt.UTC().Format(time.RFC3339),
			record.NotifyCount)
		if record.AckBy != "" {
			ui.Printf("    ack: %s at %s\n", record.AckBy, record.AckAt.UTC().Format(time.RFC3339))
			if record.AckNote != "" {
				ui.Printf("    ack note: %s\n", record.AckNote)
			}
		}
		if record.ResolvedAt != nil {
			ui.Printf("    resolved: %s (%s)\n", record.ResolvedAt.UTC().Format(time.RFC3339), record.ResolveReason)
		}
	}
	if len(filtered) == 0 {
		ui.Notef("no alerts matched the filters")
	}
	return nil
}

func runAlertsAck(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "alerts")
	var storeFlags alertStoreFlags
	var filter alertFilterFlags
	bindAlertStoreFlags(fs, &storeFlags)
	bindAlertFilters(fs, &filter)
	by := fs.String("by", "", "operator name recorded on the acknowledgement")
	note := fs.String("note", "", "free-form acknowledgement note")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("alerts", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("alerts ack", fs.Args())
	}
	match := filter.match()
	if match.Empty() {
		return usageErrHint("pass --key or at least one of --type/--certificate/--rule/--domain/--severity",
			"alerts ack: refusing to acknowledge every alert")
	}
	st, _, err := storeFlags.open()
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	lifecycle, err := alerts.NewLifecycle(st, nil, alerts.LifecycleConfig{})
	if err != nil {
		return err
	}
	changed, err := lifecycle.Acknowledge(context.Background(), match, *by, *note)
	if err != nil {
		return err
	}
	if storeFlags.json() {
		return writeJSON(ui.Out, map[string]any{"acknowledged": changed})
	}
	ui.Printf("alerts: acknowledged %d %s\n", changed, cliui.Plural(changed, "alert", "alerts"))
	return nil
}

func runAlertsSilence(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "alerts")
	var storeFlags alertStoreFlags
	var filter alertFilterFlags
	bindAlertStoreFlags(fs, &storeFlags)
	bindAlertFilters(fs, &filter)
	by := fs.String("by", "", "operator name recorded on the silence")
	note := fs.String("note", "", "free-form silence note")
	forDuration := fs.String("for", "2h", "silence duration (for example 30m or 2h)")
	until := fs.String("until", "", "explicit silence end as an RFC3339 timestamp")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("alerts", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("alerts silence", fs.Args())
	}
	match := filter.match()
	if match.Empty() {
		return usageErrHint("pass at least one of --type/--certificate/--rule/--domain/--severity",
			"alerts silence: refusing to silence every alert")
	}
	now := time.Now().UTC()
	var end time.Time
	if strings.TrimSpace(*until) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(*until))
		if err != nil {
			return usageErrHint("use an RFC3339 timestamp such as 2026-12-13T18:00:00Z", "alerts silence: invalid --until: %v", err)
		}
		end = parsed.UTC()
	} else {
		duration, err := time.ParseDuration(strings.TrimSpace(*forDuration))
		if err != nil || duration <= 0 {
			return usageErrHint("use a positive duration such as 30m or 2h", "alerts silence: invalid --for %q", *forDuration)
		}
		end = now.Add(duration)
	}
	st, _, err := storeFlags.open()
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	lifecycle, err := alerts.NewLifecycle(st, nil, alerts.LifecycleConfig{Now: func() time.Time { return now }})
	if err != nil {
		return err
	}
	silence, err := lifecycle.Silence(context.Background(), match, end, *by, *note)
	if err != nil {
		return err
	}
	if storeFlags.json() {
		return writeJSON(ui.Out, silence)
	}
	ui.Printf("alerts: silenced %s until %s\n", silence.ID, silence.Until.UTC().Format(time.RFC3339))
	return nil
}

func runAlertsSilences(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "alerts")
	var storeFlags alertStoreFlags
	bindAlertStoreFlags(fs, &storeFlags)
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("alerts", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("alerts silences", fs.Args())
	}
	st, path, err := storeFlags.open()
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	lifecycle, err := alerts.NewLifecycle(st, nil, alerts.LifecycleConfig{})
	if err != nil {
		return err
	}
	silences, err := lifecycle.Silences(context.Background())
	if err != nil {
		return err
	}
	if storeFlags.json() {
		return writeJSON(ui.Out, struct {
			Database string           `json:"database"`
			Count    int              `json:"count"`
			Silences []alerts.Silence `json:"silences"`
		}{Database: path, Count: len(silences), Silences: silences})
	}
	ui.Printf("silences: %d active\n", len(silences))
	ui.Printf("  database: %s\n", path)
	for _, silence := range silences {
		ui.Printf("  %s  %s  %s  by=%s\n", silence.ID, silence.Until.UTC().Format(time.RFC3339),
			describeMatch(silence.Match), dash(silence.CreatedBy))
		if silence.Note != "" {
			ui.Printf("    note: %s\n", silence.Note)
		}
	}
	if len(silences) == 0 {
		ui.Notef("no active silences")
	}
	return nil
}

func runAlertsUnsilence(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "alerts")
	var storeFlags alertStoreFlags
	bindAlertStoreFlags(fs, &storeFlags)
	id := fs.String("id", "", "silence id")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("alerts", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("alerts unsilence", fs.Args())
	}
	if strings.TrimSpace(*id) == "" {
		return usageErrHint("find the id with '"+prog+" alerts silences'", "alerts unsilence: --id is required")
	}
	st, _, err := storeFlags.open()
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	lifecycle, err := alerts.NewLifecycle(st, nil, alerts.LifecycleConfig{})
	if err != nil {
		return err
	}
	if err := lifecycle.Unsilence(context.Background(), *id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("alerts: silence %q not found", *id)
		}
		return err
	}
	if storeFlags.json() {
		return writeJSON(ui.Out, map[string]any{"removed": *id})
	}
	ui.Printf("alerts: removed silence %s\n", *id)
	return nil
}

func runAlertsResolve(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "alerts")
	var storeFlags alertStoreFlags
	var filter alertFilterFlags
	bindAlertStoreFlags(fs, &storeFlags)
	bindAlertFilters(fs, &filter)
	reason := fs.String("reason", "resolved by operator", "recorded resolution reason")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("alerts", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("alerts resolve", fs.Args())
	}
	match := filter.match()
	if match.Empty() {
		return usageErrHint("pass --key or at least one filter field",
			"alerts resolve: refusing to resolve every alert")
	}
	st, _, err := storeFlags.open()
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	lifecycle, err := alerts.NewLifecycle(st, nil, alerts.LifecycleConfig{})
	if err != nil {
		return err
	}
	changed, err := lifecycle.Resolve(context.Background(), match, *reason)
	if err != nil {
		return err
	}
	if storeFlags.json() {
		return writeJSON(ui.Out, map[string]any{"resolved": changed})
	}
	ui.Printf("alerts: resolved %d %s\n", changed, cliui.Plural(changed, "alert", "alerts"))
	return nil
}

func describeMatch(match alerts.Match) string {
	var parts []string
	if match.Type != "" {
		parts = append(parts, "type="+match.Type)
	}
	if match.CertificateID != "" {
		parts = append(parts, "certificate="+match.CertificateID)
	}
	if match.Rule != "" {
		parts = append(parts, "rule="+match.Rule)
	}
	if match.PrimaryDomain != "" {
		parts = append(parts, "domain="+match.PrimaryDomain)
	}
	if match.Severity != "" {
		parts = append(parts, "severity="+match.Severity)
	}
	if len(parts) == 0 {
		return "all"
	}
	return strings.Join(parts, " ")
}

func dash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}
