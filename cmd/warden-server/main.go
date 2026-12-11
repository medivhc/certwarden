// Command warden-server is the certwarden central server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/medivhc/certwarden/internal/backup"
	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage: warden-server <command> [options]

core operations:
  serve          run the HTTP server (skeleton)
  migrate        create or upgrade the SQLite schema
  version        print the build version
  help           show this help

certificate lifecycle:
  drill          offline issue -> renew -> backup -> restore -> verify drill
  verify         verify the database, certificates, private keys, and chains
  doctor         post-install self-check of runtime, data, and configuration

backup and recovery:
  backup         create a consistent backup archive
  restore        restore an archive into a data directory
  restore-drill  restore into a temporary directory and verify it

operations:
  alert-test     send one synthetic webhook alert

reserved (not implemented):
  keys dns domain agent issue order cert dashboard audit

Run 'warden-server <command> -h' for command-specific flags.`

// usageError marks command-line mistakes so main can exit 2 instead of 1.
type usageError struct{ err error }

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }

func wrapUsage(err error) error { return &usageError{err: err} }

func usageErr(format string, args ...any) error {
	return wrapUsage(fmt.Errorf(format, args...))
}

func main() {
	if err := runWithTracing(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "warden-server: %v\n", err)
		var usage *usageError
		if errors.As(err, &usage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func runWithTracing(args []string) error {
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
	return run(args)
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		return usageErr("missing command")
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprintln(os.Stdout, usage)
		return nil
	case "serve":
		return runServe(args[1:])
	case "migrate":
		return runMigrate(args[1:])
	case "backup":
		return runBackup(args[1:])
	case "verify":
		return runVerify(args[1:])
	case "restore":
		return runRestore(args[1:])
	case "restore-drill":
		return runRestoreDrill(args[1:])
	case "alert-test":
		return runAlertTest(args[1:])
	case "doctor":
		return runDoctor(args[1:])
	case "drill":
		return runDrill(args[1:])
	case "version":
		fs := flag.NewFlagSet("version", flag.ContinueOnError)
		if err := fs.Parse(args[1:]); err != nil {
			return wrapUsage(err)
		}
		if fs.NArg() > 0 {
			return usageErr("version: unexpected arguments: %v", fs.Args())
		}
		fmt.Printf("warden-server %s\n", version)
		return nil
	case "keys", "dns", "domain", "agent", "issue", "order", "cert", "dashboard", "audit":
		return errs.ErrNotImplemented
	default:
		return usageErr("unknown command %q (run 'warden-server help')", args[0])
	}
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	_ = fs.String("config", "/etc/certwarden/server.yaml", "path to server.yaml")
	if err := fs.Parse(args); err != nil {
		return wrapUsage(err)
	}
	return errs.ErrNotImplemented
}

func runMigrate(args []string) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "database path (default <data-dir>/certwarden.db)")
	if err := fs.Parse(args); err != nil {
		return wrapUsage(err)
	}
	path := *dbPath
	if path == "" {
		path = filepath.Join(*dataDir, "certwarden.db")
	}
	st, err := store.Open(path)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(context.Background()); err != nil {
		return err
	}
	fmt.Printf("migrated %s\n", path)
	return nil
}

func runBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "database path (default <data-dir>/certwarden.db)")
	out := fs.String("out", "", "output .tar.gz path")
	if err := fs.Parse(args); err != nil {
		return wrapUsage(err)
	}
	if *out == "" {
		return usageErr("backup: --out is required")
	}
	path := *dbPath
	if path == "" {
		path = filepath.Join(*dataDir, "certwarden.db")
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("backup: database %s: %w", path, err)
	}
	st, err := store.Open(path)
	if err != nil {
		return err
	}
	defer st.Close()
	manifest, err := backup.Create(context.Background(), st, *dataDir, *out)
	if err != nil {
		return err
	}
	fmt.Printf("backup %s: %d files, %s\n", *out, len(manifest.Files), manifest.CreatedAt.Format("2006-01-02T15:04:05Z"))
	return nil
}
