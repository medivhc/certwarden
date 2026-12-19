package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type checkSeedCertificate struct {
	id       string
	domain   string
	notAfter time.Time
	status   model.CertificateStatus
}

func seedCheckDB(t *testing.T, now time.Time, certs []checkSeedCertificate, renewals []*model.Renewal, agents []*model.Agent) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	for _, cert := range certs {
		status := cert.status
		if status == "" {
			status = model.CertificateActive
		}
		_, err := st.SaveCertificateVersion(ctx, store.CertificateVersionInput{
			Certificate: &model.Certificate{
				ID:                cert.id,
				PrimaryDomain:     cert.domain,
				KeyType:           protocol.KeyTypeECDSAP256,
				Issuer:            "Test CA",
				Serial:            cert.id,
				FingerprintSHA256: "fp-" + cert.id,
				NotBefore:         now.Add(-30 * 24 * time.Hour),
				NotAfter:          cert.notAfter,
				Status:            status,
				CreatedAt:         now.Add(-30 * 24 * time.Hour),
				UpdatedAt:         now.Add(-30 * 24 * time.Hour),
			},
			Names: []string{cert.domain},
			Version: &model.CertificateVersion{
				CertificateID:     cert.id,
				Version:           1,
				CertPEMPath:       "/data/" + cert.id + "/cert.pem",
				ChainPEMPath:      "/data/" + cert.id + "/chain.pem",
				FullchainPEMPath:  "/data/" + cert.id + "/fullchain.pem",
				PrivKeyEncPath:    "/data/" + cert.id + "/privkey.pem.enc",
				KeyWrap:           "aes-256-gcm:v1",
				Serial:            cert.id,
				FingerprintSHA256: "fp-" + cert.id,
				NotBefore:         now.Add(-30 * 24 * time.Hour),
				NotAfter:          cert.notAfter,
				IssuedAt:          now.Add(-30 * 24 * time.Hour),
				CreatedAt:         now.Add(-30 * 24 * time.Hour),
			},
		})
		if err != nil {
			t.Fatalf("SaveCertificateVersion(%s): %v", cert.id, err)
		}
	}
	for _, renewal := range renewals {
		if renewal.Trigger == "" {
			renewal.Trigger = model.RenewalTriggerScheduler
		}
		if err := st.CreateRenewal(ctx, renewal); err != nil {
			t.Fatalf("CreateRenewal(%s): %v", renewal.ID, err)
		}
	}
	for _, agent := range agents {
		if err := st.CreateAgent(ctx, agent); err != nil {
			t.Fatalf("CreateAgent(%s): %v", agent.ID, err)
		}
	}
	return dir
}

func checkTestOptions(dir string, now time.Time) checkOptions {
	return checkOptions{
		DataDir:         dir,
		WarnDays:        14,
		CriticalDays:    3,
		RenewalWindow:   24 * time.Hour,
		StaleAgentAfter: 15 * time.Minute,
		OverdueGrace:    time.Hour,
		DiskMinFree:     1,
		DiskWarnFree:    2,
		Now:             func() time.Time { return now },
	}
}

func TestCheckHealthyReportPasses(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	fresh := now.Add(-time.Minute)
	dir := seedCheckDB(t, now, []checkSeedCertificate{
		{id: "cert_healthy", domain: "healthy.example", notAfter: now.Add(60 * 24 * time.Hour)},
	}, []*model.Renewal{
		{
			ID:            "ren_ok",
			CertificateID: "cert_healthy",
			Status:        model.RenewalSucceeded,
			ScheduledAt:   now.Add(-2 * time.Hour),
			CreatedAt:     now.Add(-2 * time.Hour),
		},
	}, []*model.Agent{
		{ID: "agt_fresh", Name: "edge-1", Status: model.AgentActive, CreatedAt: now.Add(-time.Hour), LastSeenAt: &fresh},
	})

	report := collectCheck(checkTestOptions(dir, now))
	if !report.OK {
		t.Fatalf("healthy report has failures: %+v", report.Checks)
	}
	if report.Summary.Certificates.Active != 1 || report.Summary.Certificates.Total != 1 {
		t.Fatalf("certificate summary = %+v", report.Summary.Certificates)
	}
	if report.Summary.Renewals.Succeeded != 1 || report.Summary.Renewals.Failed != 0 {
		t.Fatalf("renewal summary = %+v", report.Summary.Renewals)
	}
	if report.Summary.Agents.Stale != 0 {
		t.Fatalf("agent summary = %+v", report.Summary.Agents)
	}
}

func TestCheckFlagsExpiryRenewalAndAgentAnomalies(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	stale := now.Add(-2 * time.Hour)
	dir := seedCheckDB(t, now, []checkSeedCertificate{
		{id: "cert_expired", domain: "expired.example", notAfter: now.Add(-time.Hour)},
		{id: "cert_critical", domain: "critical.example", notAfter: now.Add(36 * time.Hour)},
		{id: "cert_warn", domain: "warn.example", notAfter: now.Add(7 * 24 * time.Hour)},
		{id: "cert_ok", domain: "ok.example", notAfter: now.Add(60 * 24 * time.Hour)},
	}, []*model.Renewal{
		{ID: "ren_fail_1", CertificateID: "cert_expired", Status: model.RenewalFailed, ScheduledAt: now.Add(-3 * time.Hour), FinishedAt: timePtr(now.Add(-2 * time.Hour)), CreatedAt: now.Add(-3 * time.Hour)},
		{ID: "ren_fail_2", CertificateID: "cert_critical", Status: model.RenewalFailed, ScheduledAt: now.Add(-2 * time.Hour), FinishedAt: timePtr(now.Add(-90 * time.Minute)), CreatedAt: now.Add(-2 * time.Hour)},
		{ID: "ren_fail_3", CertificateID: "cert_warn", Status: model.RenewalFailed, ScheduledAt: now.Add(-time.Hour), FinishedAt: timePtr(now.Add(-time.Hour)), CreatedAt: now.Add(-time.Hour)},
		{ID: "ren_stuck", CertificateID: "cert_ok", Status: model.RenewalScheduled, ScheduledAt: now.Add(-2 * time.Hour), CreatedAt: now.Add(-2 * time.Hour)},
	}, []*model.Agent{
		{ID: "agt_stale", Name: "edge-stale", Status: model.AgentActive, CreatedAt: now.Add(-24 * time.Hour), LastSeenAt: &stale},
	})

	report := collectCheck(checkTestOptions(dir, now))
	if report.OK {
		t.Fatal("anomaly report unexpectedly passed")
	}
	certs := report.Summary.Certificates
	if certs.Total != 4 || certs.Overdue != 1 || certs.ExpiringCritical != 1 || certs.ExpiringWarn != 1 {
		t.Fatalf("certificate summary = %+v", certs)
	}
	renewals := report.Summary.Renewals
	if renewals.Failed != 3 || renewals.Overdue != 1 || renewals.LastFailureAt == "" {
		t.Fatalf("renewal summary = %+v", renewals)
	}
	if report.Summary.Agents.Stale != 1 {
		t.Fatalf("agent summary = %+v", report.Summary.Agents)
	}
	assertCheckStatus(t, report, "certificates", checkFail)
	assertCheckStatus(t, report, "renewals", checkFail)
	assertCheckStatus(t, report, "agents", checkWarn)
}

func TestCheckWarnsOnSoonExpiryAndSingleFailure(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	dir := seedCheckDB(t, now, []checkSeedCertificate{
		{id: "cert_warn", domain: "warn.example", notAfter: now.Add(7 * 24 * time.Hour)},
	}, []*model.Renewal{
		{ID: "ren_fail", CertificateID: "cert_warn", Status: model.RenewalFailed, ScheduledAt: now.Add(-time.Hour), CreatedAt: now.Add(-time.Hour)},
	}, nil)

	report := collectCheck(checkTestOptions(dir, now))
	if !report.OK {
		t.Fatalf("warning-only report should not fail: %+v", report.Checks)
	}
	assertCheckStatus(t, report, "certificates", checkWarn)
	assertCheckStatus(t, report, "renewals", checkWarn)
}

func TestCheckCommandJSONAndFailureExit(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	dir := seedCheckDB(t, now, []checkSeedCertificate{
		{id: "cert_bad", domain: "bad.example", notAfter: now.Add(-time.Hour)},
	}, nil, nil)

	ui, out, _ := newTestUI()
	err := runCheckUI(ui, []string{
		"--data-dir", dir, "--json",
		"--disk-min-free", "1", "--disk-warn-free", "2",
	})
	if err == nil {
		t.Fatal("check with an expired active certificate returned nil")
	}
	var report checkReport
	if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
		t.Fatalf("decode check report: %v\n%s", decodeErr, out.String())
	}
	if report.OK || report.Summary.Certificates.Overdue != 1 {
		t.Fatalf("report = %+v", report)
	}
	if report.Database != filepath.Join(dir, "certwarden.db") {
		t.Fatalf("database = %q", report.Database)
	}
}

func TestCheckCommandMissingDatabaseIsFailure(t *testing.T) {
	dir := t.TempDir()
	ui, out, _ := newTestUI()
	err := runCheckUI(ui, []string{"--data-dir", dir, "--disk-min-free", "1", "--disk-warn-free", "2"})
	if err == nil {
		t.Fatal("check without a database returned nil")
	}
	if !strings.Contains(out.String(), "[FAIL] database") {
		t.Fatalf("output missing database failure:\n%s", out.String())
	}
}

func TestCheckCommandValidation(t *testing.T) {
	ui, _, _ := newTestUI()
	err := runCheckUI(ui, []string{"--warn-days", "3", "--critical-days", "7"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("invalid thresholds = %v, want usageError", err)
	}
}

func assertCheckStatus(t *testing.T, report *checkReport, name, want string) {
	t.Helper()
	for _, check := range report.Checks {
		if check.Name == name {
			if check.Status != want {
				t.Fatalf("%s status = %q (%s), want %q", name, check.Status, check.Detail, want)
			}
			return
		}
	}
	t.Fatalf("check %q not found in %+v", name, report.Checks)
}

func timePtr(t time.Time) *time.Time { return &t }

func TestCheckThresholdsFromRules(t *testing.T) {
	cases := []struct {
		name           string
		rules          []alerts.Rule
		warn, critical int
	}{
		{
			name:     "default server ladder",
			rules:    alerts.DefaultRules(),
			warn:     30,
			critical: 7,
		},
		{
			name: "prometheus ladder",
			rules: []alerts.Rule{
				{Name: "expiring-30d", DaysBefore: 30, Severity: alerts.SeverityInfo},
				{Name: "expiring-14d", DaysBefore: 14, Severity: alerts.SeverityWarning},
				{Name: "expiring-3d", DaysBefore: 3, Severity: alerts.SeverityCritical},
			},
			warn:     30,
			critical: 3,
		},
		{
			name:     "single critical rule",
			rules:    []alerts.Rule{{Name: "expiring-3d", DaysBefore: 3, Severity: alerts.SeverityCritical}},
			warn:     3,
			critical: 3,
		},
		{
			name: "critical wider than warning",
			rules: []alerts.Rule{
				{Name: "early-info", DaysBefore: 3, Severity: alerts.SeverityInfo},
				{Name: "late-critical", DaysBefore: 7, Severity: alerts.SeverityCritical},
			},
			warn:     7,
			critical: 7,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			warn, critical, err := checkThresholdsFromRules(tc.rules)
			if err != nil {
				t.Fatalf("checkThresholdsFromRules: %v", err)
			}
			if warn != tc.warn || critical != tc.critical {
				t.Fatalf("thresholds = %d/%d, want %d/%d", warn, critical, tc.warn, tc.critical)
			}
		})
	}

	if _, _, err := checkThresholdsFromRules(nil); err == nil {
		t.Fatal("empty rules were accepted")
	}
	if _, _, err := checkThresholdsFromRules([]alerts.Rule{{Name: "info-only", DaysBefore: 30, Severity: alerts.SeverityInfo}}); err == nil {
		t.Fatal("ladder without a critical tier was accepted")
	}
}

func TestResolveCheckThresholdsUsesRulesFileAndExplicitOverrides(t *testing.T) {
	dir := t.TempDir()
	rulesPath := filepath.Join(dir, "alert-rules.yaml")
	rules := []alerts.Rule{
		{Name: "expiring-45d", DaysBefore: 45, Severity: alerts.SeverityInfo},
		{Name: "expiring-10d", DaysBefore: 10, Severity: alerts.SeverityCritical},
	}
	if err := alerts.SaveRulesFile(rulesPath, rules); err != nil {
		t.Fatalf("SaveRulesFile: %v", err)
	}

	warn, critical, err := resolveCheckThresholds(rulesPath, 14, 3, false, false)
	if err != nil {
		t.Fatalf("resolveCheckThresholds: %v", err)
	}
	if warn != 45 || critical != 10 {
		t.Fatalf("derived thresholds = %d/%d, want 45/10", warn, critical)
	}

	warn, critical, err = resolveCheckThresholds(rulesPath, 21, 3, true, false)
	if err != nil {
		t.Fatalf("resolveCheckThresholds with override: %v", err)
	}
	if warn != 21 || critical != 10 {
		t.Fatalf("override thresholds = %d/%d, want 21/10", warn, critical)
	}

	warn, critical, err = resolveCheckThresholds("", 14, 3, false, false)
	if err != nil {
		t.Fatalf("resolveCheckThresholds without rules: %v", err)
	}
	if warn != 14 || critical != 3 {
		t.Fatalf("default thresholds = %d/%d, want 14/3", warn, critical)
	}

	if _, _, err := resolveCheckThresholds(filepath.Join(dir, "missing.yaml"), 14, 3, false, false); err == nil {
		t.Fatal("missing rules file was accepted")
	}
}

func writeCheckBackupArchive(t *testing.T, dir, name string, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("archive"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
}

func TestCheckBackupFreshArchivePasses(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	dir := seedCheckDB(t, now, []checkSeedCertificate{
		{id: "cert_ok", domain: "ok.example", notAfter: now.Add(60 * 24 * time.Hour)},
	}, nil, nil)
	backupDir := filepath.Join(t.TempDir(), "backups")
	writeCheckBackupArchive(t, backupDir, "certwarden-old.tar.gz", now.Add(-72*time.Hour))
	writeCheckBackupArchive(t, backupDir, "certwarden-new.tar.gz.age", now.Add(-2*time.Hour))
	writeCheckBackupArchive(t, backupDir, "notes.txt", now.Add(-time.Minute))

	opts := checkTestOptions(dir, now)
	opts.BackupDir = backupDir
	opts.BackupMaxAge = 48 * time.Hour
	report := collectCheck(opts)
	if !report.OK {
		t.Fatalf("fresh backup report has failures: %+v", report.Checks)
	}
	assertCheckStatus(t, report, "backups", checkPass)
	if report.Summary.Backup == nil {
		t.Fatal("backup summary missing")
	}
	got := report.Summary.Backup
	if got.Archives != 2 || got.LatestFile != "certwarden-new.tar.gz.age" || !got.Fresh || got.LatestAt == "" {
		t.Fatalf("backup summary = %+v", got)
	}
	if got.AgeSeconds != 7200 {
		t.Fatalf("age_seconds = %d, want 7200", got.AgeSeconds)
	}
}

func TestCheckBackupStaleAndMissingWarn(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	dir := seedCheckDB(t, now, []checkSeedCertificate{
		{id: "cert_ok", domain: "ok.example", notAfter: now.Add(60 * 24 * time.Hour)},
	}, nil, nil)

	staleDir := filepath.Join(t.TempDir(), "stale")
	writeCheckBackupArchive(t, staleDir, "certwarden-old.tar.gz", now.Add(-96*time.Hour))
	opts := checkTestOptions(dir, now)
	opts.BackupDir = staleDir
	opts.BackupMaxAge = 24 * time.Hour
	report := collectCheck(opts)
	if !report.OK {
		t.Fatalf("stale backup should only warn: %+v", report.Checks)
	}
	assertCheckStatus(t, report, "backups", checkWarn)
	if report.Summary.Backup == nil || report.Summary.Backup.Fresh || report.Summary.Backup.Archives != 1 {
		t.Fatalf("stale backup summary = %+v", report.Summary.Backup)
	}

	emptyDir := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(emptyDir, 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	opts = checkTestOptions(dir, now)
	opts.BackupDir = emptyDir
	report = collectCheck(opts)
	if !report.OK {
		t.Fatalf("empty backup dir should only warn: %+v", report.Checks)
	}
	assertCheckStatus(t, report, "backups", checkWarn)
	if report.Summary.Backup == nil || report.Summary.Backup.Archives != 0 || report.Summary.Backup.Fresh {
		t.Fatalf("empty backup summary = %+v", report.Summary.Backup)
	}

	opts = checkTestOptions(dir, now)
	opts.BackupDir = filepath.Join(t.TempDir(), "does-not-exist")
	report = collectCheck(opts)
	if !report.OK {
		t.Fatalf("unreadable backup dir should only warn: %+v", report.Checks)
	}
	assertCheckStatus(t, report, "backups", checkWarn)
}

func TestCheckBackupDisabledByDefaultAndRunsWithoutDatabase(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	dir := seedCheckDB(t, now, []checkSeedCertificate{
		{id: "cert_ok", domain: "ok.example", notAfter: now.Add(60 * 24 * time.Hour)},
	}, nil, nil)
	report := collectCheck(checkTestOptions(dir, now))
	if report.Summary.Backup != nil {
		t.Fatalf("backup summary should be omitted without --backup-dir: %+v", report.Summary.Backup)
	}
	for _, item := range report.Checks {
		if item.Name == "backups" {
			t.Fatalf("backups check should be omitted without --backup-dir: %+v", item)
		}
	}

	missingData := t.TempDir()
	backupDir := filepath.Join(t.TempDir(), "backups")
	writeCheckBackupArchive(t, backupDir, "certwarden-now.tar.gz", now.Add(-time.Hour))
	opts := checkTestOptions(missingData, now)
	opts.BackupDir = backupDir
	report = collectCheck(opts)
	if report.OK {
		t.Fatal("missing database should still fail")
	}
	assertCheckStatus(t, report, "database", checkFail)
	assertCheckStatus(t, report, "backups", checkPass)
}

func TestCheckCommandBackupFlagsJSONAndValidation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	dir := seedCheckDB(t, now, []checkSeedCertificate{
		{id: "cert_ok", domain: "ok.example", notAfter: now.Add(60 * 24 * time.Hour)},
	}, nil, nil)
	backupDir := filepath.Join(t.TempDir(), "backups")
	writeCheckBackupArchive(t, backupDir, "certwarden-now.tar.gz", time.Now().UTC().Add(-time.Minute))

	ui, out, _ := newTestUI()
	err := runCheckUI(ui, []string{
		"--data-dir", dir, "--json",
		"--disk-min-free", "1", "--disk-warn-free", "2",
		"--backup-dir", backupDir, "--backup-max-age", "48h",
	})
	if err != nil {
		t.Fatalf("check with fresh backup failed: %v", err)
	}
	var report checkReport
	if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
		t.Fatalf("decode check report: %v\n%s", decodeErr, out.String())
	}
	if report.Summary.Backup == nil || !report.Summary.Backup.Fresh || report.Summary.Backup.Archives != 1 {
		t.Fatalf("backup summary = %+v", report.Summary.Backup)
	}

	ui, _, _ = newTestUI()
	err = runCheckUI(ui, []string{"--backup-max-age", "0s"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("invalid backup max age = %v, want usageError", err)
	}
}
