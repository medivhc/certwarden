package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"path/filepath"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/errs"
)

func newTestUI() (*cliui.UI, *bytes.Buffer, *bytes.Buffer) {
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	ui := cliui.New(out, errOut)
	ui.SetColor(false)
	return ui, out, errOut
}

func TestServeConfigErrorHasActionableHint(t *testing.T) {
	ui, _, errOut := newTestUI()
	missing := filepath.Join(t.TempDir(), "missing-server.yaml")
	err := runUI(ui, []string{"serve", "--config", missing})
	if err == nil {
		t.Fatal("serve with a missing config returned nil")
	}
	if hint := hintOf(err); !strings.Contains(hint, "deploy/examples/server.yaml") {
		t.Fatalf("hint = %q, want a pointer to deploy/examples/server.yaml", hint)
	}
	if code := reportError(ui, err); code != 1 {
		t.Fatalf("reportError = %d, want 1", code)
	}
	got := errOut.String()
	if !strings.Contains(got, "hint:") || !strings.Contains(got, "deploy/examples/server.yaml") {
		t.Fatalf("stderr missing actionable hint:\n%s", got)
	}
	if strings.Contains(got, "open: open") {
		t.Fatalf("stderr duplicates the open prefix:\n%s", got)
	}
}

func TestRootHelpListsCommandsAndGlobalOptions(t *testing.T) {
	ui, out, _ := newTestUI()
	if err := runUI(ui, []string{"help"}); err != nil {
		t.Fatalf("help: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"warden-server",
		"Central certificate issuance",
		"Usage:",
		"Core commands:",
		"Certificate lifecycle:",
		"Backup and recovery:",
		"Management:",
		"backup",
		"restore-drill",
		"alert-test",
		"Global options:",
		"-q, --quiet",
		"--no-color",
		"Exit codes:",
		"2  usage error",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("root help missing %q:\n%s", want, got)
		}
	}
}

func TestMissingCommandPrintsUsageToStderr(t *testing.T) {
	ui, out, errOut := newTestUI()
	err := runUI(ui, nil)
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("runUI(nil) = %v, want usageError", err)
	}
	if out.Len() != 0 {
		t.Fatalf("missing command wrote usage to stdout: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Fatalf("missing command did not print usage to stderr: %q", errOut.String())
	}
}

func TestHelpForCommandShowsFlagsAndExamples(t *testing.T) {
	ui, out, _ := newTestUI()
	if err := runUI(ui, []string{"help", "backup"}); err != nil {
		t.Fatalf("help backup: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"warden-server backup — create a consistent backup archive",
		"Usage:",
		"--out FILE",
		"Options:",
		"-out string",
		"Examples:",
		"master key is intentionally excluded",
		"Run 'warden-server help' for the command list.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("backup help missing %q:\n%s", want, got)
		}
	}
}

func TestCommandDashHReturnsErrHelpAndPrintsUsage(t *testing.T) {
	ui, out, _ := newTestUI()
	err := runUI(ui, []string{"backup", "-h"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("backup -h = %v, want flag.ErrHelp", err)
	}
	if !strings.Contains(out.String(), "Options:") {
		t.Fatalf("backup -h did not print flags:\n%s", out.String())
	}
}

func TestUnknownCommandSuggestsAndReturnsUsageError(t *testing.T) {
	ui, _, errOut := newTestUI()
	err := runUI(ui, []string{"verfy"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("unknown command = %v, want usageError", err)
	}
	if !strings.Contains(err.Error(), `did you mean "verify"?`) {
		t.Fatalf("unknown command missing suggestion: %v", err)
	}
	if !strings.Contains(hintOf(err), "help") {
		t.Fatalf("unknown command missing hint: %q", hintOf(err))
	}
	if reportError(ui, err) != 2 {
		t.Fatalf("reportError(unknown) != 2")
	}
	if !strings.Contains(errOut.String(), `did you mean "verify"`) {
		t.Fatalf("stderr missing suggestion: %q", errOut.String())
	}
}

func TestMissingRequiredFlagHasActionableHint(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "backup", args: []string{"backup"}, want: "--out is required"},
		{name: "restore backup", args: []string{"restore"}, want: "--backup is required"},
		{name: "restore data dir", args: []string{"restore", "--backup", "x.tar.gz"}, want: "--data-dir is required"},
		{name: "restore-drill", args: []string{"restore-drill"}, want: "--backup is required"},
		{name: "alert-test", args: []string{"alert-test"}, want: "--url is required"},
		{name: "drill domain", args: []string{"drill", "--domain", ""}, want: "--domain must not be empty"},
		{name: "drill ca pool", args: []string{"drill", "--ca-pool", "0"}, want: "--ca-pool must be >= 1"},
		{name: "drill fail without pool", args: []string{"drill", "--fail-ca-round", "1"}, want: "--fail-ca-round requires --ca-pool >= 2"},
		{name: "drill fail beyond renewals", args: []string{"drill", "--ca-pool", "2", "--fail-ca-round", "2", "--renewals", "1"}, want: "--fail-ca-round must not exceed --renewals"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ui, _, _ := newTestUI()
			err := runUI(ui, test.args)
			var usage *usageError
			if !errors.As(err, &usage) {
				t.Fatalf("runUI(%v) = %v, want usageError", test.args, err)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), test.want)
			}
			if hintOf(err) == "" {
				t.Fatalf("error %q has no hint", err.Error())
			}
			if reportError(ui, err) != 2 {
				t.Fatalf("reportError(%v) != 2", test.args)
			}
		})
	}
}

func TestGlobalFlagsBeforeCommand(t *testing.T) {
	ui, out, errOut := newTestUI()
	dir := t.TempDir()
	if err := runUI(ui, []string{"--quiet", "--no-color", "migrate", "--data-dir", dir}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if errOut.Len() != 0 {
		t.Fatalf("--quiet left progress on stderr: %q", errOut.String())
	}
	if !strings.Contains(out.String(), "migrated ") {
		t.Fatalf("migrate result missing: %q", out.String())
	}
}

func TestQuietAfterCommand(t *testing.T) {
	ui, out, errOut := newTestUI()
	dir := t.TempDir()
	if err := runUI(ui, []string{"migrate", "--quiet", "--data-dir", dir}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if errOut.Len() != 0 {
		t.Fatalf("--quiet left progress on stderr: %q", errOut.String())
	}
	if !strings.Contains(out.String(), "migrated ") {
		t.Fatalf("migrate result missing: %q", out.String())
	}
}

func TestVersionCommandAndFlag(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}, {"-V"}} {
		ui, out, _ := newTestUI()
		if err := runUI(ui, args); err != nil {
			t.Fatalf("runUI(%v): %v", args, err)
		}
		if got := strings.TrimSpace(out.String()); got != prog+" "+version {
			t.Fatalf("runUI(%v) = %q, want %q", args, got, prog+" "+version)
		}
	}
}

func TestManagementCommandHelpIsImplemented(t *testing.T) {
	for _, name := range []string{"keys", "dns", "domain", "agent", "issue", "order", "cert"} {
		ui, out, _ := newTestUI()
		if err := runUI(ui, []string{"help", name}); err != nil {
			t.Fatalf("help %s: %v", name, err)
		}
		got := out.String()
		if strings.Contains(got, "not implemented") {
			t.Errorf("help %s still describes a skeleton command: %q", name, got)
		}
		if !strings.Contains(got, "warden-server "+name) {
			t.Errorf("help %s missing usage: %q", name, got)
		}
	}

	ui, _, _ := newTestUI()
	err := runUI(ui, []string{"keys"})
	if err == nil || errors.Is(err, errs.ErrNotImplemented) {
		t.Fatalf("keys without subcommand = %v, want a usage error", err)
	}
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("keys without subcommand = %v, want usageError", err)
	}
}

func TestGlobalFlagAfterHelpCommand(t *testing.T) {
	ui, out, _ := newTestUI()
	ui.SetColor(true)
	if err := runUI(ui, []string{"help", "--no-color"}); err != nil {
		t.Fatalf("help --no-color: %v", err)
	}
	if strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("--no-color after help did not disable color: %q", out.String())
	}
}

func TestDryRunJSONIsCleanAndValid(t *testing.T) {
	ui, out, errOut := newTestUI()
	if err := runUI(ui, []string{"alert-test", "--dry-run", "--domain", "ux.example"}); err != nil {
		t.Fatalf("alert-test --dry-run: %v", err)
	}
	if errOut.Len() != 0 {
		t.Fatalf("dry-run wrote diagnostics to stderr: %q", errOut.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("dry-run stdout is not JSON: %v\n%s", err, out.String())
	}
	if payload["primary_domain"] != "ux.example" {
		t.Fatalf("payload primary_domain = %v", payload["primary_domain"])
	}
}

func TestReportErrorCodesAndHints(t *testing.T) {
	ui, _, _ := newTestUI()
	if code := reportError(ui, flag.ErrHelp); code != 0 {
		t.Fatalf("reportError(flag.ErrHelp) = %d, want 0", code)
	}

	ui, _, errOut := newTestUI()
	if code := reportError(ui, usageErr("bad flag")); code != 2 {
		t.Fatalf("reportError(usage) = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "hint:") {
		t.Fatalf("usage error missing default hint: %q", errOut.String())
	}

	ui, _, errOut = newTestUI()
	if code := reportError(ui, withHint(errors.New("boom"), "try this")); code != 1 {
		t.Fatalf("reportError(runtime) = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "hint: try this") {
		t.Fatalf("runtime error missing custom hint: %q", errOut.String())
	}

	ui, _, errOut = newTestUI()
	if code := reportError(ui, errs.ErrNotImplemented); code != 1 {
		t.Fatalf("reportError(not implemented) = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "reserved") {
		t.Fatalf("not-implemented error missing reserved hint: %q", errOut.String())
	}
}

func TestUnknownFlagUsesCommandHelpHint(t *testing.T) {
	ui, _, _ := newTestUI()
	err := runUI(ui, []string{"backup", "--bogus"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("unknown flag = %v, want usageError", err)
	}
	if !strings.Contains(hintOf(err), "help backup") {
		t.Fatalf("unknown flag hint = %q, want help backup", hintOf(err))
	}
}

func TestDoctorReportSummary(t *testing.T) {
	ui, out, _ := newTestUI()
	report := &doctorReport{
		OK: true,
		Checks: []doctorCheck{
			{Name: "master-key", Status: doctorPass, Detail: "loaded"},
			{Name: "backups", Status: doctorWarn, Detail: "none found"},
		},
	}
	printDoctorReport(ui, report)
	got := out.String()
	for _, want := range []string{
		"warden-server doctor",
		"[PASS] master-key: loaded",
		"[WARN] backups: none found",
		"doctor: OK (1 passed, 1 warning)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("doctor summary missing %q:\n%s", want, got)
		}
	}
}
