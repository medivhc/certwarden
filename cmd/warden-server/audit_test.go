package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

func seedAuditDB(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	now := time.Now().UTC()
	for _, entry := range []*model.AuditEntry{
		{At: now.Add(-2 * time.Hour), Actor: "admin", Action: "agent.create", Target: "agt_1", DetailJSON: `{"name":"web-1"}`},
		{At: now.Add(-time.Hour), Actor: "alice", Action: "agent.revoke", Target: "agt_2"},
	} {
		if err := st.RecordAudit(context.Background(), entry); err != nil {
			t.Fatalf("RecordAudit: %v", err)
		}
	}
	return dir
}

func TestAuditCommandReadsLog(t *testing.T) {
	dir := seedAuditDB(t)
	ui, out, errOut := newTestUI()
	if err := runAuditUI(ui, []string{"--data-dir", dir, "--since", "all"}); err != nil {
		t.Fatalf("audit: %v", err)
	}
	got := out.String()
	for _, want := range []string{"audit log: 2 entries", "agent.create", "agent.revoke", "agt_1", "agt_2", `"name":"web-1"`} {
		if !strings.Contains(got, want) {
			t.Errorf("audit output missing %q:\n%s", want, got)
		}
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr: %s", errOut.String())
	}
}

func TestAuditCommandJSONAndFilters(t *testing.T) {
	dir := seedAuditDB(t)
	ui, out, _ := newTestUI()
	if err := runAuditUI(ui, []string{"--data-dir", dir, "--since", "7d", "--action", "agent.create", "--json"}); err != nil {
		t.Fatalf("audit json: %v", err)
	}
	var report auditReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, out.String())
	}
	if report.Count != 1 || len(report.Entries) != 1 || report.Entries[0].Target != "agt_1" {
		t.Fatalf("report = %+v", report)
	}
	if report.Since == "" {
		t.Fatalf("since was not reported: %+v", report)
	}
}

func TestAuditCommandJSONEmptyEntriesIsArray(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	ui, out, _ := newTestUI()
	if err := runAuditUI(ui, []string{"--data-dir", dir, "--since", "all", "--json"}); err != nil {
		t.Fatalf("audit json: %v", err)
	}
	if strings.Contains(out.String(), `"entries": null`) {
		t.Fatalf("empty audit report emitted null entries:\n%s", out.String())
	}
	var report auditReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, out.String())
	}
	if report.Count != 0 || report.Entries == nil || len(report.Entries) != 0 {
		t.Fatalf("empty report = %+v, want count=0 entries=[]", report)
	}
}

func TestAuditCommandValidation(t *testing.T) {
	dir := seedAuditDB(t)
	ui, _, _ := newTestUI()
	err := runAuditUI(ui, []string{"--data-dir", dir, "--since", "yesterday"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("invalid since = %v, want usageError", err)
	}
	ui, _, _ = newTestUI()
	if err := runAuditUI(ui, []string{"--data-dir", dir, "--limit", "0"}); !errors.As(err, &usage) {
		t.Fatalf("invalid limit = %v, want usageError", err)
	}
	ui, _, _ = newTestUI()
	if err := runAuditUI(ui, []string{"--db", filepath.Join(t.TempDir(), "missing.db")}); err == nil {
		t.Fatal("missing database was accepted")
	}
}

func TestParseAuditBound(t *testing.T) {
	now := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		raw  string
		want time.Time
	}{
		{"", time.Time{}},
		{"all", time.Time{}},
		{"24h", now.Add(-24 * time.Hour)},
		{"2d", now.Add(-48 * time.Hour)},
		{"2026-12-12T00:00:00Z", time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)},
	} {
		got, err := parseAuditBound(test.raw, now)
		if err != nil {
			t.Fatalf("parseAuditBound(%q): %v", test.raw, err)
		}
		if !got.Equal(test.want) {
			t.Errorf("parseAuditBound(%q) = %v, want %v", test.raw, got, test.want)
		}
	}
	if _, err := parseAuditBound("-1h", now); err == nil {
		t.Fatal("negative duration was accepted")
	}
}

func seedAuditRetentionDB(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	now := time.Now().UTC()
	for _, entry := range []*model.AuditEntry{
		{At: now.Add(-100 * 24 * time.Hour), Actor: "admin", Action: "agent.create", Target: "agt_old"},
		{At: now.Add(-50 * 24 * time.Hour), Actor: "alice", Action: "agent.revoke", Target: "agt_mid"},
		{At: now.Add(-24 * time.Hour), Actor: "admin", Action: "order.create", Target: "ord_new"},
	} {
		if err := st.RecordAudit(context.Background(), entry); err != nil {
			t.Fatalf("RecordAudit: %v", err)
		}
	}
	return dir
}

func auditDatabasePath(dir string) string {
	return filepath.Join(dir, "certwarden.db")
}

func countAuditRows(t *testing.T, dir string) int {
	t.Helper()
	st, err := store.Open(auditDatabasePath(dir))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	entries, err := st.ListAudit(context.Background(), store.AuditFilter{Limit: 1000})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	return len(entries)
}

func TestAuditExportWritesJSONLReportAndChecksum(t *testing.T) {
	dir := seedAuditRetentionDB(t)
	outPath := filepath.Join(t.TempDir(), "nested", "exports", "audit.jsonl")
	ui, out, errOut := newTestUI()
	if err := runAuditUI(ui, []string{"export", "--data-dir", dir, "--out", outPath, "--json"}); err != nil {
		t.Fatalf("audit export: %v", err)
	}
	if errOut.Len() != 0 {
		t.Fatalf("audit export wrote stderr: %s", errOut.String())
	}
	var report auditExportReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode export report: %v\n%s", err, out.String())
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	sum := sha256.Sum256(raw)
	wantSHA := hex.EncodeToString(sum[:])
	if report.Database != auditDatabasePath(dir) {
		t.Fatalf("report.database = %q, want %q", report.Database, auditDatabasePath(dir))
	}
	if report.Out != outPath || report.Format != "jsonl" {
		t.Fatalf("report = %+v", report)
	}
	if report.Count != 3 || report.Bytes != int64(len(raw)) || report.SHA256 != wantSHA {
		t.Fatalf("report metadata = %+v, bytes=%d sha=%s", report, len(raw), wantSHA)
	}
	if report.Since != "" || report.Until != "" {
		t.Fatalf("unfiltered export reported a window: %+v", report)
	}
	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("stat export: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("export mode = %o, want 600", info.Mode().Perm())
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("export has %d lines, want 3:\n%s", len(lines), raw)
	}
	var targets []string
	for i, line := range lines {
		var entry model.AuditEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("decode export line %d: %v\n%s", i+1, err, line)
		}
		targets = append(targets, entry.Target)
	}
	if got := strings.Join(targets, ","); got != "agt_old,agt_mid,ord_new" {
		t.Fatalf("export order = %s, want oldest first", got)
	}

	filteredPath := filepath.Join(t.TempDir(), "filtered.jsonl")
	ui, out, _ = newTestUI()
	if err := runAuditUI(ui, []string{"export", "--data-dir", dir, "--out", filteredPath, "--action", "agent.create", "--json"}); err != nil {
		t.Fatalf("filtered audit export: %v", err)
	}
	var filtered auditExportReport
	if err := json.Unmarshal(out.Bytes(), &filtered); err != nil {
		t.Fatalf("decode filtered report: %v\n%s", err, out.String())
	}
	if filtered.Count != 1 {
		t.Fatalf("filtered export count = %d, want 1", filtered.Count)
	}
	filteredRaw, err := os.ReadFile(filteredPath)
	if err != nil {
		t.Fatalf("read filtered export: %v", err)
	}
	if !strings.Contains(string(filteredRaw), `"target":"agt_old"`) {
		t.Fatalf("filtered export does not contain matching entry: %s", filteredRaw)
	}
}

func TestAuditExportValidation(t *testing.T) {
	dir := seedAuditRetentionDB(t)
	tests := []struct {
		name string
		args []string
	}{
		{"missing out", []string{"export", "--data-dir", dir}},
		{"invalid since", []string{"export", "--data-dir", dir, "--out", filepath.Join(t.TempDir(), "x.jsonl"), "--since", "yesterday"}},
		{"unsupported limit", []string{"export", "--data-dir", dir, "--out", filepath.Join(t.TempDir(), "x.jsonl"), "--limit", "1"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ui, _, _ := newTestUI()
			err := runAuditUI(ui, test.args)
			var usage *usageError
			if !errors.As(err, &usage) {
				t.Fatalf("runAuditUI(%v) = %v, want usageError", test.args, err)
			}
			if hintOf(err) == "" {
				t.Fatalf("usage error has no hint: %v", err)
			}
		})
	}
}

func TestAuditPruneDryRunAndApply(t *testing.T) {
	dir := seedAuditRetentionDB(t)

	ui, out, _ := newTestUI()
	if err := runAuditUI(ui, []string{"prune", "--data-dir", dir, "--older-than", "30d", "--json"}); err != nil {
		t.Fatalf("audit prune dry-run: %v", err)
	}
	var dry auditPruneReport
	if err := json.Unmarshal(out.Bytes(), &dry); err != nil {
		t.Fatalf("decode prune dry-run report: %v\n%s", err, out.String())
	}
	if !dry.DryRun || dry.Matched != 2 || dry.Deleted != 0 {
		t.Fatalf("dry-run report = %+v, want dry_run=true matched=2 deleted=0", dry)
	}
	if dry.Before == "" || dry.Database != auditDatabasePath(dir) {
		t.Fatalf("dry-run report metadata = %+v", dry)
	}
	if got := countAuditRows(t, dir); got != 3 {
		t.Fatalf("dry-run changed rows: got %d, want 3", got)
	}

	ui, out, _ = newTestUI()
	if err := runAuditUI(ui, []string{"prune", "--data-dir", dir, "--older-than", "30d", "--apply", "--json"}); err != nil {
		t.Fatalf("audit prune apply: %v", err)
	}
	var applied auditPruneReport
	if err := json.Unmarshal(out.Bytes(), &applied); err != nil {
		t.Fatalf("decode prune apply report: %v\n%s", err, out.String())
	}
	if applied.DryRun || applied.Matched != 2 || applied.Deleted != 2 {
		t.Fatalf("apply report = %+v, want dry_run=false matched=2 deleted=2", applied)
	}
	st, err := store.Open(auditDatabasePath(dir))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	remaining, err := st.ListAudit(context.Background(), store.AuditFilter{})
	_ = st.Close()
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(remaining) != 1 || remaining[0].Target != "ord_new" {
		t.Fatalf("remaining after prune = %+v, want only ord_new", remaining)
	}

	ui, out, _ = newTestUI()
	if err := runAuditUI(ui, []string{"prune", "--data-dir", dir, "--older-than", "30d", "--apply", "--json"}); err != nil {
		t.Fatalf("second audit prune apply: %v", err)
	}
	var again auditPruneReport
	if err := json.Unmarshal(out.Bytes(), &again); err != nil {
		t.Fatalf("decode second prune report: %v\n%s", err, out.String())
	}
	if again.Matched != 0 || again.Deleted != 0 {
		t.Fatalf("second prune report = %+v, want 0 matched/deleted", again)
	}
}

func TestAuditPruneTextDryRunAndValidation(t *testing.T) {
	dir := seedAuditRetentionDB(t)
	ui, out, _ := newTestUI()
	if err := runAuditUI(ui, []string{"prune", "--data-dir", dir, "--older-than", "30d"}); err != nil {
		t.Fatalf("audit prune text dry-run: %v", err)
	}
	if text := out.String(); !strings.Contains(text, "would remove 2") || !strings.Contains(text, "dry-run") || !strings.Contains(text, "--apply") {
		t.Fatalf("dry-run text = %q", text)
	}
	if got := countAuditRows(t, dir); got != 3 {
		t.Fatalf("text dry-run changed rows: got %d, want 3", got)
	}

	future := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	tests := []struct {
		name string
		args []string
	}{
		{"missing older-than", []string{"prune", "--data-dir", dir}},
		{"zero seconds", []string{"prune", "--data-dir", dir, "--older-than", "0s"}},
		{"zero days", []string{"prune", "--data-dir", dir, "--older-than", "0d"}},
		{"all", []string{"prune", "--data-dir", dir, "--older-than", "all"}},
		{"invalid", []string{"prune", "--data-dir", dir, "--older-than", "yesterday"}},
		{"negative", []string{"prune", "--data-dir", dir, "--older-than", "-1d"}},
		{"future", []string{"prune", "--data-dir", dir, "--older-than", future}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ui, _, _ := newTestUI()
			err := runAuditUI(ui, test.args)
			var usage *usageError
			if !errors.As(err, &usage) {
				t.Fatalf("runAuditUI(%v) = %v, want usageError", test.args, err)
			}
		})
	}
	if got := countAuditRows(t, dir); got != 3 {
		t.Fatalf("rejected prune changed rows: got %d, want 3", got)
	}
	ui, _, _ = newTestUI()
	err := runAuditUI(ui, []string{"retain"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("unknown audit subcommand = %v, want usageError", err)
	}
}

func TestAuditHelpDocumentsRetentionCommands(t *testing.T) {
	ui, out, _ := newTestUI()
	if err := runUI(ui, []string{"help", "audit"}); err != nil {
		t.Fatalf("help audit: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"audit export --out FILE",
		"audit prune --older-than",
		"--apply",
		"--older-than",
		"JSON Lines",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("help audit missing %q:\n%s", want, got)
		}
	}
}
