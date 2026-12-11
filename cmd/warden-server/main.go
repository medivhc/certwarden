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

func main() {
	if err := runWithTracing(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "warden-server: %v\n", err)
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
		return errors.New("usage: warden-server <serve|migrate|verify|backup|restore|restore-drill|alert-test|doctor|version|keys|dns|domain|agent|issue|order|cert|dashboard|audit>")
	}
	switch args[0] {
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
	case "version":
		fmt.Printf("warden-server %s\n", version)
		return nil
	case "keys", "dns", "domain", "agent", "issue", "order", "cert", "dashboard", "audit":
		return errs.ErrNotImplemented
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	_ = fs.String("config", "/etc/certwarden/server.yaml", "path to server.yaml")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return errs.ErrNotImplemented
}

func runMigrate(args []string) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "database path (default <data-dir>/certwarden.db)")
	if err := fs.Parse(args); err != nil {
		return err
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
		return err
	}
	if *out == "" {
		return errors.New("backup: --out is required")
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
