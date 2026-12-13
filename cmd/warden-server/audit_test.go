package main

import (
	"context"
	"encoding/json"
	"errors"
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
