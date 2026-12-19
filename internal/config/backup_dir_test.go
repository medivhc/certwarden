package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadServerDefaultsBackupDirUnderDataDir(t *testing.T) {
	dataDir := t.TempDir()
	cfg, err := LoadServer(writeConfig(t, "server.yaml", fmt.Sprintf("data_dir: %q\n", dataDir)))
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if want := filepath.Join(dataDir, "backups"); cfg.BackupDir != want {
		t.Fatalf("backup_dir = %q, want %q", cfg.BackupDir, want)
	}
}

func TestLoadServerAcceptsExplicitBackupDir(t *testing.T) {
	dataDir := t.TempDir()
	backupDir := filepath.Join(t.TempDir(), "archives")
	cfg, err := LoadServer(writeConfig(t, "server.yaml",
		fmt.Sprintf("data_dir: %q\nbackup_dir: %q\n", dataDir, backupDir)))
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if cfg.BackupDir != backupDir {
		t.Fatalf("backup_dir = %q, want %q", cfg.BackupDir, backupDir)
	}
}

func TestLoadServerRejectsRelativeBackupDir(t *testing.T) {
	path := writeConfig(t, "server.yaml",
		fmt.Sprintf("data_dir: %q\nbackup_dir: relative/backups\n", t.TempDir()))
	if _, err := LoadServer(path); err == nil || !strings.Contains(err.Error(), "backup_dir") {
		t.Fatalf("LoadServer error = %v, want backup_dir rejection", err)
	}
}
