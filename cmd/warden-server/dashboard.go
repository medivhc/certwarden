package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/dashboard"
	"github.com/medivhc/certwarden/internal/store"
)

// runDashboardUI renders the static certificate dashboard from SQLite. It is
// read-only: the same builder is used by serve's periodic publisher and by the
// admin publish endpoint, so a manual render proves exactly what production
// will publish.
func runDashboardUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "dashboard")
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "explicit database path (default: <data-dir>/certwarden.db)")
	outDir := fs.String("out", "", "write index.html, styles.css, app.js and status.json to this directory")
	warning := fs.Duration("warning", dashboard.DefaultWarning, "warn when a certificate expires within this window")
	critical := fs.Duration("critical", dashboard.DefaultCritical, "mark critical when a certificate expires within this window")
	redactDomains := fs.Bool("redact-domains", false, "replace certificate domains with stable sha256 hashes")
	jsonOut := fs.Bool("json", false, "write the snapshot JSON to stdout")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("dashboard", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("dashboard", fs.Args())
	}
	if *warning <= 0 || *critical <= 0 {
		return usageErrHint("use positive durations such as --warning 720h --critical 168h",
			"dashboard: --warning and --critical must be greater than zero")
	}
	if *critical > *warning {
		return usageErrHint("keep the critical window at or below the warning window",
			"dashboard: --critical (%s) must not exceed --warning (%s)", *critical, *warning)
	}
	if *outDir == "" && !*jsonOut {
		return usageErrHint("add --out DIR to publish the static page or --json to print the snapshot",
			"dashboard: nothing to do")
	}

	path := *dbPath
	if path == "" {
		path = filepath.Join(*dataDir, "certwarden.db")
	}
	if path != ":memory:" {
		if _, err := os.Stat(path); err != nil {
			return withHint(fmt.Errorf("dashboard: database %s is not readable: %w", path, err),
				"run warden-server migrate or install.sh install first")
		}
	}
	st, err := store.Open(path)
	if err != nil {
		return withHint(err, "check that %s exists and is readable", path)
	}
	defer func() { _ = st.Close() }()

	service := dashboard.NewService(st)
	service.SetThresholds(*warning, *critical)
	service.SetRedactDomains(*redactDomains)
	now := time.Now().UTC()
	snapshot, err := service.Build(context.Background(), now)
	if err != nil {
		return withHint(err, "inspect the database with 'sqlite3 %s .schema'", path)
	}
	if *outDir != "" {
		files, err := service.Render(context.Background(), snapshot)
		if err != nil {
			return err
		}
		if err := dashboard.NewDirPublisher(*outDir).Publish(context.Background(), files); err != nil {
			return withHint(err, "check that the output directory is writable")
		}
		if !*jsonOut {
			ui.Stepf("dashboard: wrote %d files to %s", len(files), *outDir)
		}
	}
	if *jsonOut {
		if err := writeJSON(ui.Out, snapshot); err != nil {
			return err
		}
		return nil
	}
	ui.Printf("certificates: total=%d ok=%d warning=%d critical=%d expired=%d revoked=%d drift=%d\n",
		snapshot.Summary.Total, snapshot.Summary.OK, snapshot.Summary.Warning,
		snapshot.Summary.Critical, snapshot.Summary.Expired, snapshot.Summary.Revoked,
		snapshot.Summary.Drift)
	ui.Printf("generated_at: %s\n", snapshot.GeneratedAt.Format(time.RFC3339))
	return nil
}

// dashboardPublisher maps the validated dashboard.publish configuration onto a
// runtime publisher. The CLI command always writes to --out; this helper is
// only used by serve.
func dashboardPublisher(cfg config.PublishConfig) (dashboard.Publisher, error) {
	mode := cfg.Mode
	if mode == "" {
		mode = "dir"
	}
	if cfg.Dir == "" {
		return nil, fmt.Errorf("dashboard: publish.dir is required when dashboard.enabled is true")
	}
	switch mode {
	case "dir":
		return dashboard.NewDirPublisher(cfg.Dir), nil
	case "nexus-page-dir":
		timeout := 30 * time.Second
		if cfg.CommitTimeout != "" {
			parsed, err := time.ParseDuration(cfg.CommitTimeout)
			if err != nil {
				return nil, fmt.Errorf("dashboard: publish.commit_timeout: %w", err)
			}
			timeout = parsed
		}
		return dashboard.NewNexusPageDirPublisher(cfg.Dir, cfg.Anchor, cfg.CommitCommand, timeout), nil
	default:
		return nil, fmt.Errorf("dashboard: unsupported publish.mode %q", mode)
	}
}
