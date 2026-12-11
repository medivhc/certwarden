package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"medivhc/tracekit"
)

func TestRunWithTracingEmitsProcessEvents(t *testing.T) {
	dir := t.TempDir()
	tracePath := filepath.Join(dir, "trace.ndjson")
	t.Setenv("CERTWARDEN_TRACE_PATH", tracePath)
	if err := runWithTracing([]string{"migrate", "--data-dir", dir, "--db", filepath.Join(dir, "certwarden.db")}); err != nil {
		t.Fatalf("runWithTracing: %v", err)
	}
	events, err := tracekit.Query(tracekit.QueryFilter{Dir: dir, Event: "process.*"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("process events = %d, want start+stop", len(events))
	}
	for _, event := range events {
		if event.TraceID == 0 {
			t.Fatalf("event %s has no trace id", event.Name)
		}
		if event.KV["role"] != "warden-server" {
			t.Fatalf("role = %#v", event.KV["role"])
		}
	}
}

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

func TestUsageErrorsAreClassified(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"unknown"},
		{"backup"},
		{"restore"},
		{"restore-drill"},
		{"version", "extra"},
	} {
		err := run(args)
		var usage *usageError
		if !errors.As(err, &usage) {
			t.Fatalf("run(%v) = %v, want usageError", args, err)
		}
	}
}

func TestCommandHelpExitsCleanly(t *testing.T) {
	if err := run([]string{"backup", "-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("backup -h = %v, want flag.ErrHelp", err)
	}
	if err := run([]string{"version", "-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("version -h = %v, want flag.ErrHelp", err)
	}
}
