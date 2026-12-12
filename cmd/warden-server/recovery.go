package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/recovery"
)

func runVerify(args []string) error {
	return runVerifyUI(defaultUI(), args)
}

func runVerifyUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "verify")
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory to verify")
	masterKeyPath := fs.String("master-key", "", "master key file used to decrypt certificate private keys")
	skipKeyCheck := fs.Bool("skip-key-check", false, "downgrade the private-key check to a warning (not recommended)")
	allowExpired := fs.Bool("allow-expired", false, "treat expired or not-yet-valid certificates as warnings")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("verify", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("verify", fs.Args())
	}
	opts := recovery.VerifyOptions{
		AllowMissingMasterKey: *skipKeyCheck,
		AllowExpired:          *allowExpired,
	}
	if *masterKeyPath != "" {
		master, err := cryptox.LoadMasterKey(*masterKeyPath)
		if err != nil {
			return withHint(err, "the master key must be 32 raw bytes or base64; restore the original key instead of generating a new one")
		}
		opts.MasterKey = master
	}
	if !*jsonOut {
		ui.Stepf("verify: checking %s", *dataDir)
	}
	report, err := recovery.Verify(context.Background(), *dataDir, opts)
	if err != nil {
		return err
	}
	if err := printVerifyReport(ui, report, *jsonOut); err != nil {
		return err
	}
	if !report.OK {
		return withHint(errors.New("verify: recovery checks failed"), "inspect the failed certificate rows, then restore from a known-good backup if needed")
	}
	return nil
}

func runRestore(args []string) error {
	return runRestoreUI(defaultUI(), args)
}

func runRestoreUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "restore")
	backupPath := fs.String("backup", "", "backup .tar.gz to restore")
	dataDir := fs.String("data-dir", "", "target data directory")
	masterKeyPath := fs.String("master-key", "", "master key file used to verify the restored state")
	force := fs.Bool("force", false, "overwrite an existing database and non-empty target directory")
	skipRewrite := fs.Bool("skip-path-rewrite", false, "leave source absolute paths in the restored database")
	allowExpired := fs.Bool("allow-expired", false, "treat expired certificates as warnings during verification")
	maxBytes := fs.Int64("max-bytes", 0, "maximum uncompressed archive size in bytes")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	verifyRestored := fs.Bool("verify", true, "run the recovery checks after restoring")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("restore", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("restore", fs.Args())
	}
	if *backupPath == "" {
		return usageErrHint(
			"pass --backup FILE and --data-dir DIR; see '"+prog+" help restore' for a complete example",
			"restore: --backup is required",
		)
	}
	if *dataDir == "" {
		return usageErrHint(
			"pass --data-dir DIR; use --force only after confirming the target can be replaced",
			"restore: --data-dir is required",
		)
	}
	if !*jsonOut {
		ui.Stepf("restore: extracting %s", *backupPath)
	}
	result, err := recovery.Restore(context.Background(), *backupPath, *dataDir, recovery.RestoreOptions{
		Force:           *force,
		MaxBytes:        *maxBytes,
		SkipPathRewrite: *skipRewrite,
	})
	if err != nil {
		return withHint(err, "check that --backup is a certwarden archive and that --data-dir is empty or --force is set")
	}
	if !*jsonOut {
		ui.Stepf("restore: extracted %d %s", result.Files, cliui.Plural(result.Files, "file", "files"))
	}
	if !*verifyRestored {
		return printRestoreResult(ui, result, *jsonOut)
	}
	opts := recovery.VerifyOptions{AllowExpired: *allowExpired}
	if *masterKeyPath != "" {
		master, err := cryptox.LoadMasterKey(*masterKeyPath)
		if err != nil {
			return withHint(err, "the master key must be 32 raw bytes or base64; restore the original key instead of generating a new one")
		}
		opts.MasterKey = master
	} else {
		opts.AllowMissingMasterKey = true
		ui.Warnf("restore: --master-key not supplied; private-key verification skipped")
	}
	if !*jsonOut {
		ui.Stepf("restore: verifying restored certificate state")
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
		if err := writeJSON(ui.Out, payload); err != nil {
			return err
		}
	} else {
		if err := printRestoreResult(ui, result, false); err != nil {
			return err
		}
		if err := printVerifyReport(ui, report, false); err != nil {
			return err
		}
	}
	if !report.OK {
		return withHint(errors.New("restore: restored state failed verification"), "do not start the service; restore an earlier backup or investigate the reported certificate errors")
	}
	return nil
}

func runRestoreDrill(args []string) error {
	return runRestoreDrillUI(defaultUI(), args)
}

func runRestoreDrillUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "restore-drill")
	backupPath := fs.String("backup", "", "backup .tar.gz to restore into a temporary directory")
	workDir := fs.String("work-dir", "", "empty directory to restore into (default: a fresh temporary directory)")
	masterKeyPath := fs.String("master-key", "", "master key file used to decrypt certificate private keys")
	skipKeyCheck := fs.Bool("skip-key-check", false, "downgrade the private-key check to a warning (not recommended)")
	allowExpired := fs.Bool("allow-expired", false, "treat expired certificates as warnings")
	keep := fs.Bool("keep", false, "keep the restored working directory")
	maxBytes := fs.Int64("max-bytes", 0, "maximum uncompressed archive size in bytes")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("restore-drill", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("restore-drill", fs.Args())
	}
	if *backupPath == "" {
		return usageErrHint(
			"pass --backup FILE and --master-key FILE; see '"+prog+" help restore-drill'",
			"restore-drill: --backup is required",
		)
	}
	opts := recovery.VerifyOptions{
		AllowMissingMasterKey: *skipKeyCheck,
		AllowExpired:          *allowExpired,
	}
	if *masterKeyPath != "" {
		master, err := cryptox.LoadMasterKey(*masterKeyPath)
		if err != nil {
			return withHint(err, "the master key must be 32 raw bytes or base64; restore the original key instead of generating a new one")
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
	if !*jsonOut {
		if autoTemp {
			ui.Stepf("restore-drill: using temporary directory %s", target)
		}
		ui.Stepf("restore-drill: restoring %s", *backupPath)
	}
	result, err := recovery.Restore(context.Background(), *backupPath, target, recovery.RestoreOptions{MaxBytes: *maxBytes})
	if err != nil {
		return withHint(err, "check that --backup is a certwarden archive and that --work-dir is writable and empty")
	}
	if !*jsonOut {
		ui.Stepf("restore-drill: extracted %d %s", result.Files, cliui.Plural(result.Files, "file", "files"))
		ui.Stepf("restore-drill: verifying restored certificate state")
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
		if err := writeJSON(ui.Out, payload); err != nil {
			return err
		}
	} else {
		if err := printRestoreResult(ui, result, false); err != nil {
			return err
		}
		if err := printVerifyReport(ui, report, false); err != nil {
			return err
		}
		ui.Printf("restore drill completed in %s\n", time.Since(started).Round(time.Millisecond))
		if kept {
			ui.Printf("restored working directory kept at %s\n", result.Dir)
		}
	}
	if !report.OK {
		return withHint(errors.New("restore-drill: restored certificate state is not usable"), "do not attempt a real restore from this archive until the reported errors are resolved")
	}
	return nil
}

func printRestoreResult(ui *cliui.UI, result *recovery.ExtractResult, jsonOut bool) error {
	if jsonOut {
		return writeJSON(ui.Out, result)
	}
	if result == nil {
		return nil
	}
	ui.Printf("restored %s -> %s\n", result.Backup, result.Dir)
	ui.Printf("  files: %d (%s)\n", result.Files, cliui.HumanBytes(result.Bytes))
	ui.Printf("  database: %s\n", result.DatabasePath)
	if result.Manifest != nil && result.Manifest.DataDir != "" {
		ui.Printf("  source data dir: %s\n", result.Manifest.DataDir)
	}
	for _, warning := range result.Warnings {
		ui.SubWarnf("%s", warning)
	}
	return nil
}

func printVerifyReport(ui *cliui.UI, report *recovery.VerifyReport, jsonOut bool) error {
	if jsonOut {
		return writeJSON(ui.Out, report)
	}
	if report == nil {
		return nil
	}
	status := "OK"
	if !report.OK {
		status = "FAILED"
		if len(report.Errors) > 0 {
			status += fmt.Sprintf(" (%d %s)", len(report.Errors), cliui.Plural(len(report.Errors), "error", "errors"))
		}
	}
	if report.OK {
		status = ui.Green(status)
	} else {
		status = ui.Red(status)
	}
	ui.Printf("recovery check: %s\n", status)
	ui.Printf("  data dir: %s\n", report.Dir)
	ui.Printf("  database: %s (schema %d)\n", report.DatabasePath, report.SchemaVersion)
	ui.Printf("  certificates: %d, signing keys: %d\n", len(report.Certificates), report.SigningKeys)
	for _, cert := range report.Certificates {
		certStatus := cert.Status
		switch cliui.VerifyStatus(cert.Status) {
		case cliui.StatusPass:
			certStatus = ui.Green(certStatus)
		case cliui.StatusWarn:
			certStatus = ui.Yellow(certStatus)
		case cliui.StatusFail:
			certStatus = ui.Red(certStatus)
		}
		ui.Printf("  %s %s v%d: %s (expires %s, %d days left)\n",
			cert.ID, cert.PrimaryDomain, cert.Version, certStatus,
			cert.NotAfter.UTC().Format(time.RFC3339), cert.DaysLeft)
		for _, problem := range cert.Errors {
			ui.SubErrorf("%s", problem)
		}
		for _, warning := range cert.Warnings {
			ui.SubWarnf("%s", warning)
		}
	}
	for _, warning := range report.Warnings {
		ui.SubWarnf("%s", warning)
	}
	for _, problem := range report.Errors {
		ui.SubErrorf("%s", problem)
	}
	return nil
}

func writeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
