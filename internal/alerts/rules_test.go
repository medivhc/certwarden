package alerts

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefaultRulesAreValidAndWidestIsThirtyDays(t *testing.T) {
	rules := DefaultRules()
	if err := ValidateRules(rules); err != nil {
		t.Fatalf("DefaultRules invalid: %v", err)
	}
	if got := MaxDaysBefore(rules); got != 30 {
		t.Fatalf("MaxDaysBefore = %d, want 30", got)
	}
}

func TestValidateRulesRejectsBadLadders(t *testing.T) {
	cases := map[string][]Rule{
		"empty":            nil,
		"missing name":     {{DaysBefore: 7, Severity: SeverityInfo}},
		"duplicate name":   {{Name: "a", DaysBefore: 7, Severity: SeverityInfo}, {Name: "a", DaysBefore: 3, Severity: SeverityWarning}},
		"duplicate days":   {{Name: "a", DaysBefore: 7, Severity: SeverityInfo}, {Name: "b", DaysBefore: 7, Severity: SeverityCritical}},
		"negative days":    {{Name: "a", DaysBefore: -1, Severity: SeverityInfo}},
		"unknown severity": {{Name: "a", DaysBefore: 7, Severity: "page"}},
	}
	for name, rules := range cases {
		t.Run(name, func(t *testing.T) {
			if err := ValidateRules(rules); err == nil {
				t.Fatalf("ValidateRules(%+v) = nil, want error", rules)
			}
		})
	}
}

func TestSaveAndLoadRulesFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "alert-rules.yaml")
	rules := []Rule{
		{Name: "expiring-10d", DaysBefore: 10, Severity: SeverityWarning},
		{Name: "expiring-2d", DaysBefore: 2, Severity: SeverityCritical},
	}
	if err := SaveRulesFile(path, rules); err != nil {
		t.Fatalf("SaveRulesFile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("rules file mode = %o, want 600", mode)
	}
	loaded, err := LoadRulesFile(path)
	if err != nil {
		t.Fatalf("LoadRulesFile: %v", err)
	}
	if len(loaded) != len(rules) {
		t.Fatalf("loaded %d rules, want %d", len(loaded), len(rules))
	}
	for i := range rules {
		if loaded[i] != rules[i] {
			t.Fatalf("rule[%d] = %+v, want %+v", i, loaded[i], rules[i])
		}
	}
}

func TestLoadRulesFileRejectsInvalidDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alert-rules.yaml")
	if err := os.WriteFile(path, []byte("rules:\n  - name: broken\n    days_before: 5\n    severity: page\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := LoadRulesFile(path); err == nil {
		t.Fatal("LoadRulesFile accepted an unknown severity")
	}
}

func TestEvaluateExpiryPicksMostUrgentRule(t *testing.T) {
	rules := DefaultRules()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		notAfter time.Time
		wantRule string
		wantDays int
		wantOK   bool
	}{
		{"outside window", now.Add(31 * 24 * time.Hour), "", 31, false},
		{"thirty days", now.Add(30 * 24 * time.Hour), "expiring-30d", 30, true},
		{"fifteen days", now.Add(15 * 24 * time.Hour), "expiring-30d", 15, true},
		{"fourteen days", now.Add(14 * 24 * time.Hour), "expiring-14d", 14, true},
		{"eight days", now.Add(8 * 24 * time.Hour), "expiring-14d", 8, true},
		{"seven days", now.Add(7 * 24 * time.Hour), "expiring-7d", 7, true},
		{"two days", now.Add(2 * 24 * time.Hour), "expiring-7d", 2, true},
		{"one day", now.Add(24 * time.Hour), "expiring-1d", 1, true},
		{"six hours", now.Add(6 * time.Hour), "expiring-1d", 1, true},
		{"exactly now", now, "expiring-1d", 0, true},
		{"already expired", now.Add(-72 * time.Hour), "expiring-1d", 0, true},
		{"zero expiry", time.Time{}, "", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rule, days, ok := EvaluateExpiry(tc.notAfter, now, rules)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if rule.Name != tc.wantRule {
				t.Fatalf("rule = %q, want %q", rule.Name, tc.wantRule)
			}
			if days != tc.wantDays {
				t.Fatalf("days = %d, want %d", days, tc.wantDays)
			}
		})
	}
}

func TestEvaluateExpiryRoundsUpPartialDays(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	notAfter := now.Add(14*24*time.Hour + time.Hour)
	rule, days, ok := EvaluateExpiry(notAfter, now, DefaultRules())
	if !ok {
		t.Fatal("expected a match")
	}
	if days != 15 || rule.Name != "expiring-30d" {
		t.Fatalf("rule=%s days=%d, want expiring-30d/15", rule.Name, days)
	}
}
