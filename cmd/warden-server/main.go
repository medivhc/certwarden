// Command warden-server is the certwarden central server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/medivhc/certwarden/internal/backup"
	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

const prog = "warden-server"

// stdout and stderr are variables so tests can capture command output without
// spawning a subprocess.
var (
	stdout io.Writer = os.Stdout
	stderr io.Writer = os.Stderr
)

// usageError marks command-line mistakes so main can exit 2 instead of 1.
type usageError struct {
	err  error
	hint string
}

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }
func (e *usageError) Hint() string  { return e.hint }

func usageErr(format string, args ...any) error {
	return &usageError{err: fmt.Errorf(format, args...)}
}

func usageErrHint(hint, format string, args ...any) error {
	return &usageError{err: fmt.Errorf(format, args...), hint: hint}
}

// commandError attaches an actionable hint to a runtime failure.
type commandError struct {
	err  error
	hint string
}

func (e *commandError) Error() string { return e.err.Error() }
func (e *commandError) Unwrap() error { return e.err }
func (e *commandError) Hint() string  { return e.hint }

func withHint(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	return &commandError{err: err, hint: fmt.Sprintf(format, args...)}
}

type hintProvider interface {
	Hint() string
}

func hintOf(err error) string {
	var hinted hintProvider
	if errors.As(err, &hinted) {
		return hinted.Hint()
	}
	return ""
}

func defaultUI() *cliui.UI { return cliui.New(stdout, stderr) }

func main() {
	ui := defaultUI()
	if err := runWithTracingUI(ui, os.Args[1:]); err != nil {
		os.Exit(reportError(ui, err))
	}
}

// reportError prints one diagnostic and returns the process exit code.
func reportError(ui *cliui.UI, err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	ui.Errorf("%v", err)
	hint := hintOf(err)
	if hint != "" {
		ui.Hintf("%s", hint)
	}
	var usage *usageError
	if errors.As(err, &usage) {
		if hint == "" {
			ui.Hintf("run '%s help' for the command list or '%s help <command>' for details", prog, prog)
		}
		return 2
	}
	if errors.Is(err, errs.ErrNotImplemented) {
		ui.Hintf("this command is reserved; see docs/CLI.md for implemented commands")
	}
	return 1
}

func runWithTracing(args []string) error {
	return runWithTracingUI(defaultUI(), args)
}

func runWithTracingUI(ui *cliui.UI, args []string) error {
	rt, err := tracing.InitFromEnv()
	if err != nil {
		return err
	}
	defer rt.Close()
	ctx, _ := tracing.Start(context.Background(), "process")
	defer tracing.End(ctx)
	tracing.Emit(ctx, tracing.LevelInfo, "process.start",
		tracing.Str("role", "warden-server"),
		tracing.Int("pid", int64(os.Getpid())),
	)
	defer tracing.Emit(ctx, tracing.LevelInfo, "process.stop", tracing.Str("role", "warden-server"))
	return runUI(ui, args)
}

func run(args []string) error {
	return runUI(defaultUI(), args)
}

func runUI(ui *cliui.UI, args []string) error {
	args, err := ui.ParseGlobals(args)
	if err != nil {
		return usageErrHint("run '"+prog+" help' for usage", "%v", err)
	}
	if len(args) == 0 {
		ui.WithOut(ui.Err).RenderRoot(serverRootHelp(version))
		return usageErrHint("run '"+prog+" help' for the command list", "missing command")
	}
	switch args[0] {
	case "help", "-h", "--help":
		return runHelp(ui, args[1:])
	case "version", "--version", "-V":
		return runVersion(ui, args[1:])
	case "serve":
		return runServe(ui, args[1:])
	case "migrate":
		return runMigrateUI(ui, args[1:])
	case "backup":
		return runBackupUI(ui, args[1:])
	case "verify":
		return runVerifyUI(ui, args[1:])
	case "restore":
		return runRestoreUI(ui, args[1:])
	case "restore-drill":
		return runRestoreDrillUI(ui, args[1:])
	case "alert-test":
		return runAlertTestUI(ui, args[1:])
	case "doctor":
		return runDoctorUI(ui, args[1:])
	case "check":
		return runCheckUI(ui, args[1:])
	case "drill":
		return runDrillUI(ui, args[1:])
	case "audit":
		return runAuditUI(ui, args[1:])
	case "alerts":
		return runAlertsUI(ui, args[1:])
	case "dashboard":
		return runDashboardUI(ui, args[1:])
	case "keys":
		return runKeysUI(ui, args[1:])
	case "dns":
		return runDNSCommandUI(ui, args[1:])
	case "domain":
		return runDomainCommandUI(ui, args[1:])
	case "agent":
		return runAgentCommandUI(ui, args[1:])
	case "issue":
		return runIssueUI(ui, args[1:])
	case "order":
		return runOrderCommandUI(ui, args[1:])
	case "cert":
		return runCertCommandUI(ui, args[1:])
	default:
		return unknownCommand(args[0])
	}
}

func runMigrate(args []string) error {
	return runMigrateUI(defaultUI(), args)
}

func runMigrateUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "migrate")
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "database path (default <data-dir>/certwarden.db)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("migrate", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("migrate", fs.Args())
	}
	path := *dbPath
	if path == "" {
		path = filepath.Join(*dataDir, "certwarden.db")
	}
	ui.Stepf("migrate: opening %s", path)
	st, err := store.Open(path)
	if err != nil {
		return withHint(err, "check that the data directory exists and is writable")
	}
	defer st.Close()
	if err := st.Migrate(context.Background()); err != nil {
		return withHint(err, "inspect the database with 'sqlite3 %s .schema'", path)
	}
	ui.Printf("migrated %s\n", path)
	return nil
}

func runBackup(args []string) error {
	return runBackupUI(defaultUI(), args)
}

func runBackupUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "backup")
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "database path (default <data-dir>/certwarden.db)")
	out := fs.String("out", "", "output .tar.gz path")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("backup", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("backup", fs.Args())
	}
	if *out == "" {
		return usageErrHint(
			"pass --out FILE, for example: "+prog+" backup --out /var/backups/certwarden/certwarden.tar.gz",
			"backup: --out is required",
		)
	}
	path := *dbPath
	if path == "" {
		path = filepath.Join(*dataDir, "certwarden.db")
	}
	if _, err := os.Stat(path); err != nil {
		return withHint(fmt.Errorf("backup: database %s: %w", path, err), "check --data-dir/--db or run '%s migrate' first", prog)
	}
	st, err := store.Open(path)
	if err != nil {
		return withHint(err, "check that the database is readable by the current user")
	}
	defer st.Close()

	ui.Stepf("backup: snapshotting %s", path)
	started := time.Now()
	manifest, err := backup.Create(context.Background(), st, *dataDir, *out)
	if err != nil {
		return withHint(err, "check that --out is writable and has enough free space")
	}
	ui.Printf("backup %s: %d files, %s\n", *out, len(manifest.Files), manifest.CreatedAt.Format("2006-01-02T15:04:05Z"))
	if info, err := os.Stat(*out); err == nil && info.Size() >= 0 {
		// #nosec G115 -- size is a non-negative filesystem value
		ui.Printf("  size: %s\n", humanBytes(uint64(info.Size())))
	}
	ui.Printf("  duration: %s\n", time.Since(started).Round(time.Millisecond))
	return nil
}

func newFlagSet(ui *cliui.UI, name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	// Parsing errors are reported once by reportError; the flag package would
	// otherwise print a duplicate line before the actionable hint.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {
		ui.RenderCommand(serverCommandHelp(name, fs))
	}
	ui.BindFlags(fs)
	return fs
}

func commandParseError(name string, err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	return usageErrHint(
		fmt.Sprintf("run '%s help %s' for flags and examples", prog, name),
		"%s: %v", name, err,
	)
}

func unexpectedArgs(name string, args []string) error {
	return usageErrHint(
		fmt.Sprintf("run '%s help %s' for the accepted arguments", prog, name),
		"%s: unexpected arguments: %v", name, args,
	)
}

func unknownCommand(name string) error {
	message := fmt.Sprintf("unknown command %q", name)
	suggestions := cliui.Suggest(name, serverCommandNames())
	switch len(suggestions) {
	case 1:
		message += fmt.Sprintf("; did you mean %q?", suggestions[0])
	case 2:
		message += fmt.Sprintf("; did you mean %q or %q?", suggestions[0], suggestions[1])
	default:
		if len(suggestions) > 2 {
			message += fmt.Sprintf("; did you mean %q, %q, or %q?", suggestions[0], suggestions[1], suggestions[2])
		}
	}
	return usageErrHint(fmt.Sprintf("run '%s help' to list commands", prog), "%s", message)
}

// runHelp prints the root help page, or the full help page for one command.
// The command page is rendered by asking the command's own flag set for help,
// which keeps the documentation and parser in sync.
func runHelp(ui *cliui.UI, args []string) error {
	args, err := ui.ParseGlobals(args)
	if err != nil {
		return usageErrHint("run '"+prog+" help' for usage", "%v", err)
	}
	switch {
	case len(args) == 0, len(args) == 1 && (args[0] == "-h" || args[0] == "--help"):
		ui.RenderRoot(serverRootHelp(version))
		return nil
	case len(args) > 1:
		return usageErrHint("run '"+prog+" help <command>'", "help: expected at most one command name, got %d", len(args))
	}
	name := args[0]
	if name == "help" {
		ui.RenderRoot(serverRootHelp(version))
		return nil
	}
	if !isKnownCommand(name) {
		return unknownCommand(name)
	}
	err = runUI(ui, []string{name, "-h"})
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func runVersion(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "version")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("version", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("version", fs.Args())
	}
	ui.Printf("%s %s\n", prog, version)
	return nil
}

func runServe(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "serve")
	configPath := fs.String("config", "/etc/certwarden/server.yaml", "path to server.yaml")
	masterKeyPath := fs.String("master-key", "", "master key file (default: $CERTWARDEN_MASTER_KEY_FILE or <data_dir>/master.key)")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("serve", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("serve", fs.Args())
	}
	return runServeWithConfig(*configPath, *masterKeyPath)
}
