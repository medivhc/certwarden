package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/store"
)

func prepareDoctorFixture(t *testing.T) (dataDir, keyPath, backupDir string) {
	t.Helper()
	dataDir = t.TempDir()
	keyPath = filepath.Join(t.TempDir(), "master.key")
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32))
	if err := os.WriteFile(keyPath, []byte(key+"\n"), 0o600); err != nil {
		t.Fatalf("write master key: %v", err)
	}
	st, err := store.Open(filepath.Join(dataDir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	backupDir = t.TempDir()
	archive := filepath.Join(backupDir, "certwarden-20260101T000000Z.tar.gz")
	if err := os.WriteFile(archive, []byte("placeholder"), 0o600); err != nil {
		t.Fatalf("write backup: %v", err)
	}
	return dataDir, keyPath, backupDir
}

func findCheck(t *testing.T, report *doctorReport, name string) doctorCheck {
	t.Helper()
	for _, check := range report.Checks {
		if check.Name == name {
			return check
		}
	}
	t.Fatalf("check %q not found in %+v", name, report.Checks)
	return doctorCheck{}
}

func TestDoctorHealthyInstallation(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	configPath := filepath.Join(t.TempDir(), "server.yaml")
	config := "listen: \"127.0.0.1:8443\"\npublic_url: \"https://warden.example\"\nalerts:\n  webhook_url: \"https://hooks.example/certwarden\"\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	report := collectDoctor(doctorOptions{
		DataDir:   dataDir,
		MasterKey: keyPath,
		Config:    configPath,
		BackupDir: backupDir,
		Now:       func() time.Time { return time.Now().UTC() },
	})
	if !report.OK {
		t.Fatalf("expected OK report, got %+v", report.Checks)
	}
	if got := findCheck(t, report, "recovery"); got.Status != doctorPass {
		t.Fatalf("recovery = %+v", got)
	}
	if got := findCheck(t, report, "alerts"); got.Status != doctorPass {
		t.Fatalf("alerts = %+v", got)
	}
	if got := findCheck(t, report, "backups"); got.Status != doctorPass {
		t.Fatalf("backups = %+v", got)
	}
}

func TestDoctorFailsWithoutDatabase(t *testing.T) {
	dataDir := t.TempDir()
	keyPath := filepath.Join(t.TempDir(), "master.key")
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
	if err := os.WriteFile(keyPath, []byte(key), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	report := collectDoctor(doctorOptions{DataDir: dataDir, MasterKey: keyPath})
	if report.OK {
		t.Fatal("expected failure without a database")
	}
	if got := findCheck(t, report, "database"); got.Status != doctorFail {
		t.Fatalf("database = %+v", got)
	}
}

func TestDoctorWarnsOnLooseKeyPermissions(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	report := collectDoctor(doctorOptions{DataDir: dataDir, MasterKey: keyPath, BackupDir: backupDir})
	if !report.OK {
		t.Fatalf("expected OK report, got %+v", report.Checks)
	}
	if got := findCheck(t, report, "master-key"); got.Status != doctorWarn {
		t.Fatalf("master-key = %+v", got)
	}
}

func TestDoctorFailsOnWorldWritableDataDir(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	if err := os.Chmod(dataDir, 0o777); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	report := collectDoctor(doctorOptions{DataDir: dataDir, MasterKey: keyPath, BackupDir: backupDir})
	if report.OK {
		t.Fatal("expected failure for a world-writable data directory")
	}
	if got := findCheck(t, report, "data-dir"); got.Status != doctorFail {
		t.Fatalf("data-dir = %+v", got)
	}
}

func TestDoctorFlagsPrivateKeyMaterialInConfig(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	configPath := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(configPath, []byte("listen: \"127.0.0.1:8443\"\nkey: |\n  -----BEGIN PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	report := collectDoctor(doctorOptions{
		DataDir: dataDir, MasterKey: keyPath, Config: configPath, BackupDir: backupDir,
	})
	if report.OK {
		t.Fatal("expected failure when the config embeds private key material")
	}
	if got := findCheck(t, report, "config"); got.Status != doctorFail {
		t.Fatalf("config = %+v", got)
	}
}

func TestDoctorWarnsOnEmptyWebhook(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	configPath := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(configPath, []byte("listen: \"127.0.0.1:8443\"\npublic_url: \"https://warden.example\"\nalerts:\n  webhook_url: \"\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	report := collectDoctor(doctorOptions{
		DataDir: dataDir, MasterKey: keyPath, Config: configPath, BackupDir: backupDir,
	})
	if !report.OK {
		t.Fatalf("expected OK with a warning, got %+v", report.Checks)
	}
	if got := findCheck(t, report, "alerts"); got.Status != doctorWarn {
		t.Fatalf("alerts = %+v", got)
	}
}

func TestScalarValue(t *testing.T) {
	text := "listen: \"127.0.0.1:8443\"\npublic_url: https://warden.example # ingress\n"
	if got, ok := scalarValue(text, "listen"); !ok || got != "127.0.0.1:8443" {
		t.Fatalf("listen = %q %v", got, ok)
	}
	if got, ok := scalarValue(text, "public_url"); !ok || got != "https://warden.example" {
		t.Fatalf("public_url = %q %v", got, ok)
	}
	if _, ok := scalarValue(text, "missing"); ok {
		t.Fatal("missing key reported as present")
	}
}
