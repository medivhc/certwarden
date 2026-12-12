package drill

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRunFullChain(t *testing.T) {
	work := filepath.Join(t.TempDir(), "drill")
	report, err := Run(context.Background(), Options{WorkDir: work})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report == nil || !report.OK {
		t.Fatalf("report = %+v", report)
	}
	if report.CertificateID == "" {
		t.Fatal("certificate id is empty")
	}
	if report.InitialVersion != 1 || report.RenewedVersion != 2 {
		t.Fatalf("versions = %d -> %d, want 1 -> 2", report.InitialVersion, report.RenewedVersion)
	}
	if !report.RenewedNotAfter.After(report.InitialNotAfter) {
		t.Fatalf("renewed expiry %s is not after initial %s", report.RenewedNotAfter, report.InitialNotAfter)
	}
	if report.BackupFiles == 0 || report.RestoredFiles == 0 || report.RestoredCertificates != 1 {
		t.Fatalf("backup/restore counts = %d/%d/%d", report.BackupFiles, report.RestoredFiles, report.RestoredCertificates)
	}
	for _, path := range []string{report.BackupPath, filepath.Join(report.RestoreDir, "certwarden.db")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("artifact %s: %v", path, err)
		}
	}
	wantSteps := []string{"master-key", "migrate", "issue", "renew", "metrics", "backup", "restore", "verify"}
	if len(report.Steps) != len(wantSteps) {
		t.Fatalf("steps = %+v", report.Steps)
	}
	for i, name := range wantSteps {
		if report.Steps[i].Name != name || report.Steps[i].Status != "ok" {
			t.Fatalf("step %d = %+v, want %s ok", i, report.Steps[i], name)
		}
	}
}

func TestRunReusesMasterKey(t *testing.T) {
	work := t.TempDir()
	first, err := Run(context.Background(), Options{WorkDir: work, Domain: "one.drill.internal"})
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	keyBefore, err := os.ReadFile(first.MasterKeyPath)
	if err != nil {
		t.Fatalf("read master key: %v", err)
	}
	second, err := Run(context.Background(), Options{WorkDir: work, Domain: "two.drill.internal"})
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	keyAfter, err := os.ReadFile(second.MasterKeyPath)
	if err != nil {
		t.Fatalf("read master key again: %v", err)
	}
	if string(keyBefore) != string(keyAfter) {
		t.Fatal("drill overwrote the existing master key")
	}
	if second.CertificateID == first.CertificateID {
		t.Fatalf("second run reused certificate id %s", second.CertificateID)
	}
}

func TestRunProgressCallback(t *testing.T) {
	var seen []Step
	report, err := Run(context.Background(), Options{
		WorkDir: filepath.Join(t.TempDir(), "drill"),
		OnStep: func(step Step) {
			seen = append(seen, step)
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(seen) != len(report.Steps) {
		t.Fatalf("callback steps = %d, report steps = %d", len(seen), len(report.Steps))
	}
	for i, step := range seen {
		if step.Name != report.Steps[i].Name || step.Status != "ok" {
			t.Fatalf("callback step %d = %+v, report = %+v", i, step, report.Steps[i])
		}
	}
}

func TestRunCleansTemporaryWorkDir(t *testing.T) {
	report, err := Run(context.Background(), Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Kept {
		t.Fatalf("temporary work dir was not removed: %s", report.WorkDir)
	}
	if _, err := os.Stat(report.WorkDir); !os.IsNotExist(err) {
		t.Fatalf("work dir still exists: %v", err)
	}
}
