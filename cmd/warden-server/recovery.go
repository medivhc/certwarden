package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/recovery"
)

func runVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory to verify")
	masterKeyPath := fs.String("master-key", "", "master key file used to decrypt certificate private keys")
	skipKeyCheck := fs.Bool("skip-key-check", false, "downgrade the private-key check to a warning (not recommended)")
	allowExpired := fs.Bool("allow-expired", false, "treat expired or not-yet-valid certificates as warnings")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := fs.Parse(args); err != nil {
		return wrapUsage(err)
	}
	opts := recovery.VerifyOptions{
		AllowMissingMasterKey: *skipKeyCheck,
		AllowExpired:          *allowExpired,
	}
	if *masterKeyPath != "" {
		master, err := cryptox.LoadMasterKey(*masterKeyPath)
		if err != nil {
			return err
		}
		opts.MasterKey = master
	}
	report, err := recovery.Verify(context.Background(), *dataDir, opts)
	if err != nil {
		return err
	}
	if err := printVerifyReport(report, *jsonOut); err != nil {
		return err
	}
	if !report.OK {
		return errors.New("verify: recovery checks failed")
	}
	return nil
}

func runRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	backupPath := fs.String("backup", "", "backup .tar.gz to restore")
	dataDir := fs.String("data-dir", "", "target data directory")
	masterKeyPath := fs.String("master-key", "", "master key file used to verify the restored state")
	force := fs.Bool("force", false, "overwrite an existing database and non-empty target directory")
	skipRewrite := fs.Bool("skip-path-rewrite", false, "leave source absolute paths in the restored database")
	allowExpired := fs.Bool("allow-expired", false, "treat expired certificates as warnings during verification")
	maxBytes := fs.Int64("max-bytes", 0, "maximum uncompressed archive size in bytes")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	verifyRestored := fs.Bool("verify", true, "run the recovery checks after restoring")
	if err := fs.Parse(args); err != nil {
		return wrapUsage(err)
	}
	if *backupPath == "" {
		return usageErr("restore: --backup is required")
	}
	if *dataDir == "" {
		return usageErr("restore: --data-dir is required")
	}
	result, err := recovery.Restore(context.Background(), *backupPath, *dataDir, recovery.RestoreOptions{
		Force:           *force,
		MaxBytes:        *maxBytes,
		SkipPathRewrite: *skipRewrite,
	})
	if err != nil {
		return err
	}
	if !*verifyRestored {
		return printRestoreResult(result, *jsonOut)
	}
	opts := recovery.VerifyOptions{AllowExpired: *allowExpired}
	if *masterKeyPath != "" {
		master, err := cryptox.LoadMasterKey(*masterKeyPath)
		if err != nil {
			return err
		}
		opts.MasterKey = master
	} else {
		opts.AllowMissingMasterKey = true
		fmt.Fprintln(os.Stderr, "restore: warning: --master-key not supplied; private-key verification skipped")
	}
	report, err := recovery.Verify(context.Background(), result.Dir, opts)
	if err != nil {
		return err
	}
	if *jsonOut {
		payload := struct {
			Restore *recovery.ExtractResult `json:"restore"`
			Verify  *recovery.VerifyReport  `json:"verify"`
		}{Restore: result, Verify: report}
		if err := writeJSON(payload); err != nil {
			return err
		}
	} else {
		if err := printRestoreResult(result, false); err != nil {
			return err
		}
		if err := printVerifyReport(report, false); err != nil {
			return err
		}
	}
	if !report.OK {
		return errors.New("restore: restored state failed verification")
	}
	return nil
}

func runRestoreDrill(args []string) error {
	fs := flag.NewFlagSet("restore-drill", flag.ContinueOnError)
	backupPath := fs.String("backup", "", "backup .tar.gz to restore into a temporary directory")
	workDir := fs.String("work-dir", "", "empty directory to restore into (default: a fresh temporary directory)")
	masterKeyPath := fs.String("master-key", "", "master key file used to decrypt certificate private keys")
	skipKeyCheck := fs.Bool("skip-key-check", false, "downgrade the private-key check to a warning (not recommended)")
	allowExpired := fs.Bool("allow-expired", false, "treat expired certificates as warnings")
	keep := fs.Bool("keep", false, "keep the restored working directory")
	maxBytes := fs.Int64("max-bytes", 0, "maximum uncompressed archive size in bytes")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := fs.Parse(args); err != nil {
		return wrapUsage(err)
	}
	if *backupPath == "" {
		return usageErr("restore-drill: --backup is required")
	}
	opts := recovery.VerifyOptions{
		AllowMissingMasterKey: *skipKeyCheck,
		AllowExpired:          *allowExpired,
	}
	if *masterKeyPath != "" {
		master, err := cryptox.LoadMasterKey(*masterKeyPath)
		if err != nil {
			return err
		}
		opts.MasterKey = master
	}

	target := *workDir
	autoTemp := false
	if target == "" {
		dir, err := os.MkdirTemp("", "certwarden-drill-*")
		if err != nil {
			return fmt.Errorf("restore-drill: create temporary directory: %w", err)
		}
		target = dir
		autoTemp = true
	}
	kept := *keep || !autoTemp
	// Only a directory created by this command is removed automatically. An
	// explicit --work-dir is owned by the operator and is never deleted.
	defer func() {
		if autoTemp && !*keep {
			_ = os.RemoveAll(target)
		}
	}()

	started := time.Now()
	result, err := recovery.Restore(context.Background(), *backupPath, target, recovery.RestoreOptions{MaxBytes: *maxBytes})
	if err != nil {
		return err
	}
	report, err := recovery.Verify(context.Background(), result.Dir, opts)
	if err != nil {
		return err
	}
	report.Dir = result.Dir
	if *jsonOut {
		payload := struct {
			Restore *recovery.ExtractResult `json:"restore"`
			Verify  *recovery.VerifyReport  `json:"verify"`
			Kept    bool                    `json:"kept"`
			Elapsed string                  `json:"elapsed"`
		}{
			Restore: result,
			Verify:  report,
			Kept:    kept,
			Elapsed: time.Since(started).String(),
		}
		if err := writeJSON(payload); err != nil {
			return err
		}
	} else {
		if err := printRestoreResult(result, false); err != nil {
			return err
		}
		if err := printVerifyReport(report, false); err != nil {
			return err
		}
		fmt.Printf("restore drill completed in %s\n", time.Since(started).Round(time.Millisecond))
		if kept {
			fmt.Printf("restored working directory kept at %s\n", result.Dir)
		}
	}
	if !report.OK {
		return errors.New("restore-drill: restored certificate state is not usable")
	}
	return nil
}

func printRestoreResult(result *recovery.ExtractResult, jsonOut bool) error {
	if jsonOut {
		return writeJSON(result)
	}
	if result == nil {
		return nil
	}
	fmt.Printf("restored %s -> %s\n", result.Backup, result.Dir)
	fmt.Printf("  files: %d (%d bytes)\n", result.Files, result.Bytes)
	fmt.Printf("  database: %s\n", result.DatabasePath)
	if result.Manifest != nil && result.Manifest.DataDir != "" {
		fmt.Printf("  source data dir: %s\n", result.Manifest.DataDir)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(os.Stderr, "  warning: %s\n", warning)
	}
	return nil
}

func printVerifyReport(report *recovery.VerifyReport, jsonOut bool) error {
	if jsonOut {
		return writeJSON(report)
	}
	if report == nil {
		return nil
	}
	status := "OK"
	if !report.OK {
		status = "FAILED"
	}
	fmt.Printf("recovery check: %s\n", status)
	fmt.Printf("  data dir: %s\n", report.Dir)
	fmt.Printf("  database: %s (schema %d)\n", report.DatabasePath, report.SchemaVersion)
	fmt.Printf("  certificates: %d, signing keys: %d\n", len(report.Certificates), report.SigningKeys)
	for _, cert := range report.Certificates {
		fmt.Printf("  %s %s v%d: %s (expires %s, %d days left)\n",
			cert.ID, cert.PrimaryDomain, cert.Version, cert.Status,
			cert.NotAfter.UTC().Format(time.RFC3339), cert.DaysLeft)
		for _, problem := range cert.Errors {
			fmt.Fprintf(os.Stderr, "    error: %s\n", problem)
		}
		for _, warning := range cert.Warnings {
			fmt.Fprintf(os.Stderr, "    warning: %s\n", warning)
		}
	}
	for _, warning := range report.Warnings {
		fmt.Fprintf(os.Stderr, "  warning: %s\n", warning)
	}
	for _, problem := range report.Errors {
		fmt.Fprintf(os.Stderr, "  error: %s\n", problem)
	}
	return nil
}

func writeJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
