package drill

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	if report.SimulatedAt.IsZero() {
		t.Fatal("report did not record the simulated clock")
	}
	if !report.SimulatedAt.After(report.InitialNotAfter) {
		t.Fatalf("simulated clock %s never passed the initial expiry %s", report.SimulatedAt, report.InitialNotAfter)
	}
	if !report.SimulatedAt.Before(report.RenewedNotAfter) {
		t.Fatalf("simulated clock %s is after the renewed expiry %s", report.SimulatedAt, report.RenewedNotAfter)
	}
	if want := int(renewBefore / time.Hour); report.RenewBeforeHours != want {
		t.Fatalf("renew_before_hours = %d, want %d", report.RenewBeforeHours, want)
	}
	if !report.RenewedDueAt.Equal(report.RenewedNotAfter.Add(-renewBefore)) {
		t.Fatalf("renewed_due_at = %s, want %s", report.RenewedDueAt, report.RenewedNotAfter.Add(-renewBefore))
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

func TestRunRotatesCAsAcrossRenewalRounds(t *testing.T) {
	work := filepath.Join(t.TempDir(), "ca-rotation")
	report, err := Run(context.Background(), Options{
		WorkDir:  work,
		Domain:   "rotation.ca.drill.internal",
		Renewals: 3,
		CAPool:   3,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !report.OK {
		t.Fatalf("report not ok: %+v", report)
	}
	if report.CAPoolSize != 3 {
		t.Fatalf("CA pool = %d, want 3", report.CAPoolSize)
	}
	if len(report.CAIssuances) != 4 {
		t.Fatalf("issuances = %+v, want one per version", report.CAIssuances)
	}
	wantCAs := []string{"certwarden drill CA", "certwarden drill CA 2", "certwarden drill CA 3", "certwarden drill CA"}
	for i, want := range wantCAs {
		if report.CAIssuances[i].Version != i+1 || report.CAIssuances[i].CA != want {
			t.Fatalf("issuance %d = %+v, want version %d on %q", i, report.CAIssuances[i], i+1, want)
		}
		if report.CAIssuances[i].Fallback {
			t.Fatalf("issuance %d unexpectedly used fallback", i)
		}
	}
	if report.CARotations != 3 {
		t.Fatalf("CA rotations = %d, want 3", report.CARotations)
	}
	if report.CAFallbacks != 0 {
		t.Fatalf("CA fallbacks = %d, want 0", report.CAFallbacks)
	}
	// GC keeps the current and previous version on disk; each retained version
	// must have an encrypted key and no plaintext sibling.
	encrypted := 0
	err = filepath.WalkDir(report.DataDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		switch entry.Name() {
		case "privkey.pem.enc":
			encrypted++
		case "privkey.pem":
			return fmt.Errorf("plaintext private key at %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk data dir: %v", err)
	}
	if encrypted < 2 {
		t.Fatalf("encrypted versions on disk = %d, want >= 2", encrypted)
	}
}

func TestRunSimulatesPrimaryCAFailureAndFallback(t *testing.T) {
	work := filepath.Join(t.TempDir(), "ca-failover")
	report, err := Run(context.Background(), Options{
		WorkDir:     work,
		Domain:      "rotation.failover.drill.internal",
		Renewals:    2,
		CAPool:      2,
		FailCARound: 1,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !report.OK {
		t.Fatalf("report not ok: %+v", report)
	}
	if report.CAFallbacks != 1 {
		t.Fatalf("CA fallbacks = %d, want 1", report.CAFallbacks)
	}
	if len(report.CAIssuances) != 3 {
		t.Fatalf("issuances = %+v, want 3", report.CAIssuances)
	}
	round1 := report.CAIssuances[1]
	if !round1.Fallback || round1.Version != 2 {
		t.Fatalf("round 1 issuance = %+v, want version 2 with fallback", round1)
	}
	if report.RenewedVersion != 3 {
		t.Fatalf("renewed version = %d, want 3", report.RenewedVersion)
	}
}

func TestRunRejectsInvalidCAOptions(t *testing.T) {
	if _, err := Run(context.Background(), Options{FailCARound: 1, CAPool: 1}); err == nil {
		t.Fatal("Run accepted --fail-ca-round without a CA pool")
	}
	if _, err := Run(context.Background(), Options{FailCARound: 3, CAPool: 2, Renewals: 2}); err == nil {
		t.Fatal("Run accepted --fail-ca-round beyond the renewal count")
	}
}
