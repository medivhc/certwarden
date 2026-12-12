package main

import (
	"bytes"
	"errors"
	"flag"
	"path/filepath"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/cliui"
)

func newTestUI() (*cliui.UI, *bytes.Buffer, *bytes.Buffer) {
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	ui := cliui.New(out, errOut)
	ui.SetColor(false)
	return ui, out, errOut
}

func TestAgentRootHelp(t *testing.T) {
	ui, out, _ := newTestUI()
	if err := runUI(ui, []string{"help"}); err != nil {
		t.Fatalf("help: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"warden-agent",
		"Certificate distribution client",
		"Usage:",
		"Agent lifecycle:",
		"Utility:",
		"run",
		"enroll",
		"doctor",
		"Global options:",
		"Exit codes:",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("agent help missing %q:\n%s", want, got)
		}
	}
}

func TestAgentMissingCommandPrintsUsageToStderr(t *testing.T) {
	ui, out, errOut := newTestUI()
	err := runUI(ui, nil)
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("runUI(nil) = %v, want usageError", err)
	}
	if out.Len() != 0 {
		t.Fatalf("missing command wrote to stdout: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Fatalf("missing command did not write usage to stderr: %q", errOut.String())
	}
}

func TestAgentConfigErrorHasActionableHint(t *testing.T) {
	ui, _, errOut := newTestUI()
	missing := filepath.Join(t.TempDir(), "missing-agent.yaml")
	err := runWithConfigUI(ui, "once", []string{"--config", missing})
	if err == nil {
		t.Fatal("once with a missing config returned nil")
	}
	if hint := hintOf(err); !strings.Contains(hint, "deploy/examples/agent.yaml") {
		t.Fatalf("hint = %q, want a pointer to deploy/examples/agent.yaml", hint)
	}
	if code := reportError(ui, err); code != 1 {
		t.Fatalf("reportError = %d, want 1", code)
	}
	got := errOut.String()
	if !strings.Contains(got, "hint:") || !strings.Contains(got, "deploy/examples/agent.yaml") {
		t.Fatalf("stderr missing actionable hint:\n%s", got)
	}
	if strings.Contains(got, "open: open") {
		t.Fatalf("stderr duplicates the open prefix:\n%s", got)
	}
}

func TestAgentImplementedCommandHelp(t *testing.T) {
	ui, out, _ := newTestUI()
	if err := runUI(ui, []string{"help", "run"}); err != nil {
		t.Fatalf("help run: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"warden-agent run — run the agent loop",
		"Usage:",
		"--config FILE",
		"Options:",
		"-config string",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("run help missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "skeleton") || strings.Contains(got, "not implemented") {
		t.Errorf("run help still describes an implemented command as a skeleton:\n%s", got)
	}
}

func TestAgentDashHReturnsErrHelp(t *testing.T) {
	ui, out, _ := newTestUI()
	if err := runUI(ui, []string{"run", "-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("run -h = %v, want flag.ErrHelp", err)
	}
	if !strings.Contains(out.String(), "Options:") {
		t.Fatalf("run -h did not print flags: %q", out.String())
	}
}

func TestAgentUnknownCommandSuggests(t *testing.T) {
	ui, _, errOut := newTestUI()
	err := runUI(ui, []string{"rnu"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("rnu = %v, want usageError", err)
	}
	if !strings.Contains(err.Error(), `did you mean "run"?`) {
		t.Fatalf("rnu missing suggestion: %v", err)
	}
	if reportError(ui, err) != 2 {
		t.Fatalf("reportError(rnu) != 2")
	}
	if !strings.Contains(errOut.String(), "hint:") {
		t.Fatalf("rnu missing hint: %q", errOut.String())
	}
}

func TestAgentVersionAndFlag(t *testing.T) {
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

func TestAgentGlobalQuietAndColorFlags(t *testing.T) {
	ui, out, _ := newTestUI()
	ui.SetColor(true)
	if err := runUI(ui, []string{"--quiet", "help", "--no-color"}); err != nil {
		t.Fatalf("help with global flags: %v", err)
	}
	if strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("--no-color did not disable color: %q", out.String())
	}
}

func TestAgentUnknownFlagHint(t *testing.T) {
	ui, _, _ := newTestUI()
	err := runUI(ui, []string{"run", "--bogus"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("unknown flag = %v, want usageError", err)
	}
	if !strings.Contains(hintOf(err), "help run") {
		t.Fatalf("unknown flag hint = %q", hintOf(err))
	}
}
