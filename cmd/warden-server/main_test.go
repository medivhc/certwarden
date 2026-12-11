package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunMigrateAndBackup(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "certwarden.db")
	if err := runMigrate([]string{"--data-dir", dir, "--db", db}); err != nil {
		t.Fatalf("runMigrate: %v", err)
	}
	if _, err := os.Stat(db); err != nil {
		t.Fatalf("database not created: %v", err)
	}
	out := filepath.Join(t.TempDir(), "certwarden-backup.tar.gz")
	if err := runBackup([]string{"--data-dir", dir, "--db", db, "--out", out}); err != nil {
		t.Fatalf("runBackup: %v", err)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("backup is empty")
	}
}

func TestRunBackupRequiresOutput(t *testing.T) {
	if err := runBackup([]string{"--data-dir", t.TempDir()}); err == nil {
		t.Fatal("expected error without --out")
	}
}
