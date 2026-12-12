package drill

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRunMultipleRenewalRounds(t *testing.T) {
	work := filepath.Join(t.TempDir(), "rotation")
	report, err := Run(context.Background(), Options{
		WorkDir:  work,
		Domain:   "rotation.drill.internal",
		Renewals: 3,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report == nil || !report.OK {
		t.Fatalf("report = %+v", report)
	}
	if report.InitialVersion != 1 {
		t.Fatalf("initial version = %d, want 1", report.InitialVersion)
	}
	if report.Renewals != 3 {
		t.Fatalf("renewals = %d, want 3", report.Renewals)
	}
	if report.RenewedVersion != 4 {
		t.Fatalf("renewed version = %d, want 4", report.RenewedVersion)
	}
	if !report.RenewedNotAfter.After(report.InitialNotAfter) {
		t.Fatalf("renewed expiry %s is not after initial %s", report.RenewedNotAfter, report.InitialNotAfter)
	}
	// Every round must leave an encrypted key and no plaintext private key.
	if matches, err := filepath.Glob(filepath.Join(report.DataDir, "certs", "*", "*", "privkey.pem")); err != nil {
		t.Fatalf("glob plaintext keys: %v", err)
	} else if len(matches) != 0 {
		t.Fatalf("plaintext private keys written: %v", matches)
	}
	encrypted, err := filepath.Glob(filepath.Join(report.DataDir, "certs", "*", "*", "privkey.pem.enc"))
	if err != nil {
		t.Fatalf("glob encrypted keys: %v", err)
	}
	if len(encrypted) == 0 {
		t.Fatal("no encrypted private keys written")
	}
	if _, err := os.Stat(report.BackupPath); err != nil {
		t.Fatalf("backup artifact: %v", err)
	}
}

func TestRunRejectsNonPositiveRenewalsAsOneRound(t *testing.T) {
	// Negative values are normalized to one round rather than failing an
	// internal caller; the CLI rejects them before they reach this layer.
	work := filepath.Join(t.TempDir(), "default-renewal")
	report, err := Run(context.Background(), Options{WorkDir: work, Renewals: -2})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Renewals != 1 || report.RenewedVersion != 2 {
		t.Fatalf("renewals/version = %d/%d, want 1/2", report.Renewals, report.RenewedVersion)
	}
}
