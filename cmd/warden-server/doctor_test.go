//go:build linux

// The doctor permission/disk checks are Linux-specific; warden-server is only
// delivered on Linux. Keeping this test file Linux-only lets the Windows agent
// job run the rest of the server package without false permission failures.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/store"
)

func prepareDoctorFixture(t *testing.T) (dataDir, keyPath, backupDir string) {
	t.Helper()
	dataDir = t.TempDir()
	if err := os.Chmod(dataDir, 0o755); err != nil {
		t.Fatalf("chmod data dir: %v", err)
	}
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
	if err := os.Chmod(backupDir, 0o755); err != nil {
		t.Fatalf("chmod backup dir: %v", err)
	}
	archive := filepath.Join(backupDir, "certwarden-20260101T000000Z.tar.gz")
	if err := os.WriteFile(archive, []byte("placeholder"), 0o600); err != nil {
		t.Fatalf("write backup: %v", err)
	}
	return dataDir, keyPath, backupDir
}

// testDoctorOptions pins the disk thresholds low so tests do not depend on the
// build host's free space. Tests that exercise disk thresholds override them.
func testDoctorOptions(dataDir, keyPath, backupDir string) doctorOptions {
	return doctorOptions{
		DataDir:      dataDir,
		MasterKey:    keyPath,
		BackupDir:    backupDir,
		DiskMinFree:  1,
		DiskWarnFree: 1,
	}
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

	opts := testDoctorOptions(dataDir, keyPath, backupDir)
	opts.Config = configPath
	opts.Now = func() time.Time { return time.Now().UTC() }
	report := collectDoctor(opts)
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
	if got := findCheck(t, report, "disk"); got.Status != doctorPass {
		t.Fatalf("disk = %+v", got)
	}
	if got := findCheck(t, report, "data-dir"); got.Status != doctorPass {
		t.Fatalf("data-dir = %+v", got)
	}
}

func TestDoctorFailsWithoutDatabase(t *testing.T) {
	dataDir := t.TempDir()
	keyPath := filepath.Join(t.TempDir(), "master.key")
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
	if err := os.WriteFile(keyPath, []byte(key), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	report := collectDoctor(testDoctorOptions(dataDir, keyPath, ""))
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
	report := collectDoctor(testDoctorOptions(dataDir, keyPath, backupDir))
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
	report := collectDoctor(testDoctorOptions(dataDir, keyPath, backupDir))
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
	opts := testDoctorOptions(dataDir, keyPath, backupDir)
	opts.Config = configPath
	report := collectDoctor(opts)
	if report.OK {
		t.Fatal("expected failure when the config embeds private key material")
	}
	if got := findCheck(t, report, "config"); got.Status != doctorFail {
		t.Fatalf("config = %+v", got)
	}
}

func TestDoctorRejectsConfigThatServeWouldReject(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	configPath := filepath.Join(t.TempDir(), "server.yaml")
	config := "listen: \"127.0.0.1:8443\"\npublic_url: \"https://warden.example\"\nunknown_field: true\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	opts := testDoctorOptions(dataDir, keyPath, backupDir)
	opts.Config = configPath
	report := collectDoctor(opts)
	if report.OK {
		t.Fatal("doctor accepted a config that serve would reject")
	}
	got := findCheck(t, report, "config")
	if got.Status != doctorFail {
		t.Fatalf("config = %+v", got)
	}
	if !strings.Contains(got.Detail, "unknown_field") {
		t.Fatalf("config detail should name the unknown field: %q", got.Detail)
	}
}

func TestDoctorWarnsOnEmptyWebhook(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	configPath := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(configPath, []byte("listen: \"127.0.0.1:8443\"\npublic_url: \"https://warden.example\"\nalerts:\n  webhook_url: \"\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	opts := testDoctorOptions(dataDir, keyPath, backupDir)
	opts.Config = configPath
	report := collectDoctor(opts)
	if !report.OK {
		t.Fatalf("expected OK with a warning, got %+v", report.Checks)
	}
	if got := findCheck(t, report, "alerts"); got.Status != doctorWarn {
		t.Fatalf("alerts = %+v", got)
	}
}

func TestDoctorWarnsOnGroupWritableDataDir(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	// /tmp or the caller's umask may make t.TempDir group-writable on some
	// hosts; set the mode explicitly so this test only exercises checkDir.
	if err := os.Chmod(dataDir, 0o775); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	report := collectDoctor(testDoctorOptions(dataDir, keyPath, backupDir))
	if !report.OK {
		t.Fatalf("group-writable data dir should warn, not fail: %+v", report.Checks)
	}
	if got := findCheck(t, report, "data-dir"); got.Status != doctorWarn {
		t.Fatalf("data-dir = %+v", got)
	}
}

func TestDoctorDiskThresholds(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	const oneTiB = uint64(1) << 40
	tests := []struct {
		name string
		min  uint64
		warn uint64
		want string
	}{
		{name: "fail-high-threshold", min: oneTiB, warn: oneTiB, want: doctorFail},
		{name: "warn-high-threshold", min: 1, warn: oneTiB, want: doctorWarn},
		{name: "pass-low-threshold", min: 1, warn: 1, want: doctorPass},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := testDoctorOptions(dataDir, keyPath, backupDir)
			opts.DiskMinFree = tc.min
			opts.DiskWarnFree = tc.warn
			report := collectDoctor(opts)
			got := findCheck(t, report, "disk")
			if got.Status != tc.want {
				t.Fatalf("disk = %+v, want status %s", got, tc.want)
			}
			if tc.want == doctorFail && report.OK {
				t.Fatal("disk FAIL should clear report.OK")
			}
			if tc.want != doctorFail && !report.OK {
				t.Fatalf("disk %s should not fail the report: %+v", tc.want, report.Checks)
			}
		})
	}
}

func TestDoctorUsesDefaultDiskThreshold(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	free, err := freeDisk(dataDir)
	if err != nil {
		t.Skipf("freeDisk: %v", err)
	}
	if free < defaultDiskMinFree {
		t.Skipf("free disk %s is below the default %s fail threshold; run on a host with more free space",
			humanBytes(free), humanBytes(defaultDiskMinFree))
	}
	report := collectDoctor(doctorOptions{DataDir: dataDir, MasterKey: keyPath, BackupDir: backupDir})
	got := findCheck(t, report, "disk")
	want := doctorPass
	if free < defaultDiskWarnFree {
		want = doctorWarn
	}
	if got.Status != want {
		t.Fatalf("disk = %+v, want %s for %s free", got, want, humanBytes(free))
	}
}

func TestDoctorAcceptsDiskThresholdFlags(t *testing.T) {
	dataDir, keyPath, backupDir := prepareDoctorFixture(t)
	ui, out, _ := newTestUI()
	err := runDoctorUI(ui, []string{
		"--data-dir", dataDir,
		"--master-key", keyPath,
		"--backup-dir", backupDir,
		"--disk-min-free", "1MiB",
		"--disk-warn-free", "1MiB",
		"--json",
	})
	if err != nil {
		t.Fatalf("doctor with disk flags: %v", err)
	}
	var report doctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode doctor JSON: %v\n%s", err, out.String())
	}
	if !report.OK {
		t.Fatalf("expected OK report with low thresholds, got %+v", report.Checks)
	}
	if got := findCheck(t, &report, "disk"); got.Status != doctorPass {
		t.Fatalf("disk = %+v", got)
	}
}

func TestDoctorRejectsInvalidDiskThreshold(t *testing.T) {
	for _, args := range [][]string{
		{"--disk-min-free", "not-a-size"},
		{"--disk-warn-free", "0"},
	} {
		ui, _, _ := newTestUI()
		err := runDoctorUI(ui, args)
		var usage *usageError
		if !errors.As(err, &usage) {
			t.Fatalf("runDoctorUI(%v) = %v, want usageError", args, err)
		}
		if usage.Hint() == "" {
			t.Fatalf("runDoctorUI(%v) has no hint", args)
		}
	}
}

func TestParseByteSize(t *testing.T) {
	tests := []struct {
		in   string
		want uint64
		ok   bool
	}{
		{in: "512MiB", want: 512 << 20, ok: true},
		{in: "512 MiB", want: 512 << 20, ok: true},
		{in: "2GiB", want: 2 << 30, ok: true},
		{in: "1KiB", want: 1024, ok: true},
		{in: "1MB", want: 1_000_000, ok: true},
		{in: "42", want: 42, ok: true},
		{in: "0", ok: false},
		{in: "", ok: false},
		{in: "12XB", ok: false},
		{in: "1.5GiB", ok: false},
	}
	for _, tc := range tests {
		got, err := parseByteSize(tc.in)
		if tc.ok && err != nil {
			t.Errorf("parseByteSize(%q): %v", tc.in, err)
			continue
		}
		if !tc.ok && err == nil {
			t.Errorf("parseByteSize(%q) = %d, want error", tc.in, got)
			continue
		}
		if tc.ok && got != tc.want {
			t.Errorf("parseByteSize(%q) = %d, want %d", tc.in, got, tc.want)
		}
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
