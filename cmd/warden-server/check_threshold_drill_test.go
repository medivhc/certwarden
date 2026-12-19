package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

// TestP61AlertThresholdDrill is the executable threshold drill behind
// `make alert-threshold-drill`. It seeds certificates on the exact day
// boundaries from docs/alert-thresholds.md and verifies:
//   - check's built-in 14d WARN / 3d FAIL defaults;
//   - the bundled alert-rules.yaml ladder deriving 30d WARN / 7d FAIL;
//   - explicit --warn-days/--critical-days overrides winning over rules_file;
//   - alert rule evaluation rounding and severity around the 30/14/7/1d edges.
func TestP61AlertThresholdDrill(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	prevNow := checkNow
	checkNow = func() time.Time { return now }
	t.Cleanup(func() { checkNow = prevNow })
	rulesPath := filepath.Join("..", "..", "deploy", "examples", "alert-rules.yaml")

	t.Run("check defaults 14/3", func(t *testing.T) {
		dir := seedCheckDB(t, now, []checkSeedCertificate{
			{id: "cert_15d", domain: "d15.example", notAfter: now.Add(15 * 24 * time.Hour)},
			{id: "cert_14d", domain: "d14.example", notAfter: now.Add(14 * 24 * time.Hour)},
			{id: "cert_13d", domain: "d13.example", notAfter: now.Add(13 * 24 * time.Hour)},
			{id: "cert_3d", domain: "d03.example", notAfter: now.Add(3 * 24 * time.Hour)},
			{id: "cert_2d", domain: "d02.example", notAfter: now.Add(2 * 24 * time.Hour)},
		}, nil, nil)
		report := collectCheck(checkTestOptions(dir, now))
		certs := report.Summary.Certificates
		if certs.Total != 5 || certs.Active != 5 || certs.ExpiringWarn != 2 || certs.ExpiringCritical != 1 || certs.Overdue != 0 {
			t.Fatalf("default threshold summary = %+v, want total=5 active=5 warn=2 critical=1", certs)
		}
		assertCheckStatus(t, report, "certificates", checkFail)
	})

	t.Run("rules file derives 30/7", func(t *testing.T) {
		dir := seedCheckDB(t, now, []checkSeedCertificate{
			{id: "cert_31d", domain: "d31.example", notAfter: now.Add(31 * 24 * time.Hour)},
			{id: "cert_30d", domain: "d30.example", notAfter: now.Add(30 * 24 * time.Hour)},
			{id: "cert_29d", domain: "d29.example", notAfter: now.Add(29 * 24 * time.Hour)},
			{id: "cert_7d", domain: "d07.example", notAfter: now.Add(7 * 24 * time.Hour)},
			{id: "cert_6d", domain: "d06.example", notAfter: now.Add(6 * 24 * time.Hour)},
			{id: "cert_1d", domain: "d01.example", notAfter: now.Add(1 * 24 * time.Hour)},
		}, nil, nil)

		ui, out, _ := newTestUI()
		err := runCheckUIAt(ui, []string{
			"--data-dir", dir, "--json", "--rules-file", rulesPath,
			"--disk-min-free", "1", "--disk-warn-free", "2",
		}, func() time.Time { return now })
		var usage *usageError
		if errors.As(err, &usage) {
			t.Fatalf("check rejected bundled rules file: %v", err)
		}
		if err == nil {
			t.Fatal("check with critical certificates returned nil")
		}
		var report checkReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
			t.Fatalf("decode check report: %v\n%s", decodeErr, out.String())
		}
		certs := report.Summary.Certificates
		if certs.Total != 6 || certs.Active != 6 || certs.ExpiringWarn != 2 || certs.ExpiringCritical != 2 || certs.Overdue != 0 {
			t.Fatalf("rules-derived summary = %+v, want total=6 active=6 warn=2 critical=2", certs)
		}
		assertCheckStatus(t, &report, "certificates", checkFail)
	})

	t.Run("explicit flags override rules file per field", func(t *testing.T) {
		dir := seedCheckDB(t, now, []checkSeedCertificate{
			{id: "cert_11d", domain: "d11.example", notAfter: now.Add(11 * 24 * time.Hour)},
			{id: "cert_9d", domain: "d09.example", notAfter: now.Add(9 * 24 * time.Hour)},
			{id: "cert_5d", domain: "d05.example", notAfter: now.Add(5 * 24 * time.Hour)},
			{id: "cert_4d", domain: "d04.example", notAfter: now.Add(4 * 24 * time.Hour)},
		}, nil, nil)

		ui, out, _ := newTestUI()
		err := runCheckUIAt(ui, []string{
			"--data-dir", dir, "--json", "--rules-file", rulesPath,
			"--warn-days", "10", "--critical-days", "5",
			"--disk-min-free", "1", "--disk-warn-free", "2",
		}, func() time.Time { return now })
		if err == nil {
			t.Fatal("check with critical certificates returned nil")
		}
		var report checkReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
			t.Fatalf("decode check report: %v\n%s", decodeErr, out.String())
		}
		certs := report.Summary.Certificates
		if certs.Total != 4 || certs.Active != 4 || certs.ExpiringWarn != 2 || certs.ExpiringCritical != 1 || certs.Overdue != 0 {
			t.Fatalf("override summary = %+v, want total=4 active=4 warn=2 critical=1", certs)
		}

		ui, _, _ = newTestUI()
		err = runCheckUIAt(ui, []string{
			"--data-dir", dir, "--warn-days", "3", "--critical-days", "7",
			"--disk-min-free", "1", "--disk-warn-free", "2",
		}, func() time.Time { return now })
		var usage *usageError
		if !errors.As(err, &usage) {
			t.Fatalf("critical > warn error = %v, want usageError", err)
		}
	})

	t.Run("evaluate expiry boundaries round up", func(t *testing.T) {
		rules, err := alerts.LoadRulesFile(rulesPath)
		if err != nil {
			t.Fatalf("LoadRulesFile(%s): %v", rulesPath, err)
		}
		cases := []struct {
			name     string
			notAfter time.Time
			wantRule string
			wantDays int
			wantOK   bool
			wantSev  string
		}{
			{"31d outside", now.Add(31 * 24 * time.Hour), "", 31, false, ""},
			{"30d info edge", now.Add(30 * 24 * time.Hour), "expiring-30d", 30, true, alerts.SeverityInfo},
			{"29d info", now.Add(29 * 24 * time.Hour), "expiring-30d", 29, true, alerts.SeverityInfo},
			{"14d warning edge", now.Add(14 * 24 * time.Hour), "expiring-14d", 14, true, alerts.SeverityWarning},
			{"8d warning", now.Add(8 * 24 * time.Hour), "expiring-14d", 8, true, alerts.SeverityWarning},
			{"7d12h rounds to 8d", now.Add(7*24*time.Hour + 12*time.Hour), "expiring-14d", 8, true, alerts.SeverityWarning},
			{"7d critical edge", now.Add(7 * 24 * time.Hour), "expiring-7d", 7, true, alerts.SeverityCritical},
			{"6d23h rounds to 7d", now.Add(6*24*time.Hour + 23*time.Hour), "expiring-7d", 7, true, alerts.SeverityCritical},
			{"1d critical edge", now.Add(24 * time.Hour), "expiring-1d", 1, true, alerts.SeverityCritical},
			{"expired clamps to 0", now.Add(-time.Hour), "expiring-1d", 0, true, alerts.SeverityCritical},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rule, days, ok := alerts.EvaluateExpiry(tc.notAfter, now, rules)
				if ok != tc.wantOK || rule.Name != tc.wantRule || rule.Severity != tc.wantSev || days != tc.wantDays {
					t.Fatalf("EvaluateExpiry = rule=%q severity=%q days=%d ok=%v, want rule=%q severity=%q days=%d ok=%v",
						rule.Name, rule.Severity, days, ok, tc.wantRule, tc.wantSev, tc.wantDays, tc.wantOK)
				}
			})
		}
	})
}
