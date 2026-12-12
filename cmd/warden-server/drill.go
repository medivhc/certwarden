package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/drill"
)

// runDrill exercises install-adjacent lifecycle code: issue, renew, backup,
// restore, and verify. It uses an ephemeral local CA and an isolated work
// directory; it never contacts a public ACME CA or the live data directory.
func runDrill(args []string) error {
	return runDrillUI(defaultUI(), args)
}

func runDrillUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "drill")
	workDir := fs.String("work-dir", "", "directory for drill data, backup, and restored state (default: temporary)")
	domain := fs.String("domain", drill.DefaultDomain, "primary certificate name")
	renewals := fs.Int("renewals", 1, "forced renewal rounds after the initial issue (rotation drill)")
	caPool := fs.Int("ca-pool", 1, "number of ephemeral CAs rotated across renewal rounds (>=1)")
	failCARound := fs.Int("fail-ca-round", 0, "make this 1-based round's primary CA fail once to exercise fallback (requires --ca-pool >= 2; 0 disables)")
	keep := fs.Bool("keep", false, "keep an automatically created work directory")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("drill", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("drill", fs.Args())
	}
	if *domain == "" {
		return usageErrHint("omit --domain to use the safe default "+drill.DefaultDomain, "drill: --domain must not be empty")
	}
	if *renewals < 1 {
		return usageErrHint("--renewals must be at least 1", "drill: --renewals must be >= 1")
	}
	if *caPool < 1 {
		return usageErrHint("--ca-pool must be at least 1", "drill: --ca-pool must be >= 1")
	}
	if *failCARound < 0 {
		return usageErrHint("--fail-ca-round must not be negative", "drill: --fail-ca-round must be >= 0")
	}
	if *failCARound > 0 {
		if *caPool < 2 {
			return usageErrHint("fallback needs at least two CAs; add --ca-pool 2", "drill: --fail-ca-round requires --ca-pool >= 2")
		}
		if *failCARound > *renewals {
			return usageErrHint("choose a round within --renewals", "drill: --fail-ca-round must not exceed --renewals")
		}
	}

	var onStep func(drill.Step)
	streamed := false
	if !*jsonOut {
		ui.Stepf("drill: starting offline certificate lifecycle")
		if *workDir != "" {
			ui.Stepf("drill: using work directory %s", *workDir)
		}
		onStep = func(step drill.Step) {
			streamed = true
			status := cliui.StatusPass
			if step.Status != "ok" {
				status = cliui.StatusFail
			}
			ui.Progressf(status, step.Name, step.DurationMS, step.Detail)
		}
	}

	started := time.Now()
	report, err := drill.Run(context.Background(), drill.Options{
		WorkDir:     *workDir,
		Domain:      *domain,
		Renewals:    *renewals,
		CAPool:      *caPool,
		FailCARound: *failCARound,
		Keep:        *keep,
		OnStep:      onStep,
	})
	if report == nil {
		return withHint(err, "check that --work-dir is writable and has enough free space")
	}
	if *jsonOut {
		if encodeErr := writeJSON(ui.Out, report); encodeErr != nil {
			return fmt.Errorf("drill: encode report: %w", encodeErr)
		}
	} else {
		printDrillReport(ui, report, time.Since(started), streamed)
	}
	if err != nil || !report.OK {
		if err == nil {
			err = errors.New("drill: one or more steps failed")
		}
		return withHint(err, "rerun with --work-dir DIR --keep to inspect the failed step's artifacts")
	}
	return nil
}

func printDrillReport(ui *cliui.UI, report *drill.Report, elapsed time.Duration, streamed bool) {
	status := "OK"
	if !report.OK {
		status = "FAILED"
		status = ui.Red(status)
	} else {
		status = ui.Green(status)
	}
	ui.Printf("certwarden drill: %s\n", status)
	ui.Printf("  work dir:   %s\n", report.WorkDir)
	ui.Printf("  data dir:   %s\n", report.DataDir)
	ui.Printf("  restore:    %s\n", report.RestoreDir)
	ui.Printf("  backup:     %s\n", report.BackupPath)
	ui.Printf("  domain:     %s\n", report.Domain)
	if report.CertificateID != "" {
		ui.Printf("  certificate: %s (v%d -> v%d)\n", report.CertificateID, report.InitialVersion, report.RenewedVersion)
	}
	if report.CAPoolSize > 0 {
		ui.Printf("  CA pool:    %d (rotations %d, fallbacks %d)\n", report.CAPoolSize, report.CARotations, report.CAFallbacks)
	}
	if report.Kept {
		ui.Printf("  artifacts:  kept\n")
	} else {
		ui.Printf("  artifacts:  removed (work dir was temporary)\n")
	}
	ui.Printf("  duration:   %s\n", elapsed.Round(time.Millisecond))
	if streamed {
		succeeded := 0
		for _, step := range report.Steps {
			if step.Status == "ok" {
				succeeded++
			}
		}
		ui.Printf("  steps:      %d/%d succeeded\n", succeeded, len(report.Steps))
	} else {
		ui.Printf("  steps:\n")
		for _, step := range report.Steps {
			stepStatus := step.Status
			if step.Status == "ok" {
				stepStatus = ui.Green(stepStatus)
			} else {
				stepStatus = ui.Red(stepStatus)
			}
			detail := ""
			if step.Detail != "" {
				detail = " — " + step.Detail
			}
			ui.Printf("    %-12s %-6s %5dms%s\n", step.Name, stepStatus, step.DurationMS, detail)
		}
	}
	for _, problem := range report.Errors {
		ui.SubErrorf("%s", problem)
	}
}
