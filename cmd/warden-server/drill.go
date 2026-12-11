package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/medivhc/certwarden/internal/drill"
)

// runDrill exercises install-adjacent lifecycle code: issue, renew, backup,
// restore, and verify. It uses an ephemeral local CA and an isolated work
// directory; it never contacts a public ACME CA or the live data directory.
func runDrill(args []string) error {
	fs := flag.NewFlagSet("drill", flag.ContinueOnError)
	workDir := fs.String("work-dir", "", "directory for drill data, backup, and restored state (default: temporary)")
	domain := fs.String("domain", drill.DefaultDomain, "primary certificate name")
	keep := fs.Bool("keep", false, "keep an automatically created work directory")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := fs.Parse(args); err != nil {
		return wrapUsage(err)
	}
	if *domain == "" {
		return usageErr("drill: --domain must not be empty")
	}

	started := time.Now()
	report, err := drill.Run(context.Background(), drill.Options{
		WorkDir: *workDir,
		Domain:  *domain,
		Keep:    *keep,
	})
	if report == nil {
		return err
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if encodeErr := enc.Encode(report); encodeErr != nil {
			return fmt.Errorf("drill: encode report: %w", encodeErr)
		}
	} else {
		printDrillReport(report, time.Since(started))
	}
	if err != nil || !report.OK {
		if err == nil {
			err = errors.New("drill: one or more steps failed")
		}
		return err
	}
	return nil
}

func printDrillReport(report *drill.Report, elapsed time.Duration) {
	status := "OK"
	if !report.OK {
		status = "FAILED"
	}
	fmt.Printf("certwarden drill: %s\n", status)
	fmt.Printf("  work dir:   %s\n", report.WorkDir)
	fmt.Printf("  data dir:   %s\n", report.DataDir)
	fmt.Printf("  restore:    %s\n", report.RestoreDir)
	fmt.Printf("  backup:     %s\n", report.BackupPath)
	fmt.Printf("  domain:     %s\n", report.Domain)
	if report.CertificateID != "" {
		fmt.Printf("  certificate: %s (v%d -> v%d)\n", report.CertificateID, report.InitialVersion, report.RenewedVersion)
	}
	if report.Kept {
		fmt.Printf("  artifacts:  kept\n")
	} else {
		fmt.Printf("  artifacts:  removed (work dir was temporary)\n")
	}
	fmt.Printf("  duration:   %s\n", elapsed.Round(time.Millisecond))
	fmt.Printf("  steps:\n")
	for _, step := range report.Steps {
		detail := ""
		if step.Detail != "" {
			detail = " — " + step.Detail
		}
		fmt.Printf("    %-12s %-6s %5dms%s\n", step.Name, step.Status, step.DurationMS, detail)
	}
	for _, problem := range report.Errors {
		fmt.Printf("  error: %s\n", problem)
	}
}
