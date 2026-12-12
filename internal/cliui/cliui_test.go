package cliui

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"
)

func newBufferedUI() (*UI, *bytes.Buffer, *bytes.Buffer) {
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	ui := New(out, errOut)
	ui.SetColor(false)
	return ui, out, errOut
}

func TestParseGlobals(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		rest    []string
		quiet   bool
		color   bool
		wantErr bool
	}{
		{name: "quiet", args: []string{"--quiet", "backup", "--out", "x"}, rest: []string{"backup", "--out", "x"}, quiet: true},
		{name: "quiet equals false", args: []string{"--quiet=false", "drill"}, rest: []string{"drill"}},
		{name: "shorthand", args: []string{"-q", "verify"}, rest: []string{"verify"}, quiet: true},
		{name: "no color", args: []string{"--no-color", "help"}, rest: []string{"help"}},
		{name: "color always", args: []string{"--color=always", "drill"}, rest: []string{"drill"}, color: true},
		{name: "color space", args: []string{"--color", "never", "drill"}, rest: []string{"drill"}},
		{name: "command flags stay put", args: []string{"backup", "--quiet"}, rest: []string{"backup", "--quiet"}},
		{name: "missing color value", args: []string{"--color"}, wantErr: true},
		{name: "invalid color", args: []string{"--color=rainbow", "drill"}, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ui, _, _ := newBufferedUI()
			rest, err := ui.ParseGlobals(test.args)
			if test.wantErr {
				if err == nil {
					t.Fatalf("ParseGlobals(%v) accepted invalid input", test.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseGlobals(%v): %v", test.args, err)
			}
			if strings.Join(rest, "\x00") != strings.Join(test.rest, "\x00") {
				t.Fatalf("rest = %v, want %v", rest, test.rest)
			}
			if ui.Quiet() != test.quiet {
				t.Fatalf("quiet = %v, want %v", ui.Quiet(), test.quiet)
			}
			if ui.ColorEnabled() != test.color {
				t.Fatalf("color = %v, want %v", ui.ColorEnabled(), test.color)
			}
		})
	}
}

func TestQuietSuppressesProgressButNotWarnings(t *testing.T) {
	ui, _, errOut := newBufferedUI()
	ui.Stepf("backup: snapshotting database")
	if !strings.Contains(errOut.String(), "==> backup: snapshotting database") {
		t.Fatalf("progress missing: %q", errOut.String())
	}

	ui.SetQuiet(true)
	errOut.Reset()
	ui.Stepf("backup: writing archive")
	ui.Progressf(StatusPass, "verify", 12, "1 certificate")
	if errOut.Len() != 0 {
		t.Fatalf("quiet printed progress: %q", errOut.String())
	}

	ui.Warnf("backups are older than 48h")
	if !strings.Contains(errOut.String(), "warning: backups are older than 48h") {
		t.Fatalf("warning suppressed by quiet: %q", errOut.String())
	}
}

func TestCheckfFormatsAlignedStatus(t *testing.T) {
	ui, out, _ := newBufferedUI()
	ui.Checkf(StatusPass, "master-key", "loaded %s", "/etc/certwarden/master.key")
	ui.Checkf(StatusWarn, "backups", "none found")
	ui.Checkf(StatusFail, "data-dir", "")

	got := out.String()
	for _, want := range []string{
		"  [PASS] master-key: loaded /etc/certwarden/master.key",
		"  [WARN] backups: none found",
		"  [FAIL] data-dir\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("doctor output missing %q:\n%s", want, got)
		}
	}
}

func TestColorOutput(t *testing.T) {
	ui, out, errOut := newBufferedUI()
	ui.SetColor(true)
	ui.Checkf(StatusPass, "version", "ok")
	ui.Warnf("careful")
	if !strings.Contains(out.String(), ansiGreen) {
		t.Fatalf("pass label is not green: %q", out.String())
	}
	if !strings.Contains(errOut.String(), ansiYellow) {
		t.Fatalf("warning is not yellow: %q", errOut.String())
	}
	if !strings.Contains(out.String(), ansiReset) {
		t.Fatalf("color output has no reset: %q", out.String())
	}

	ui.SetColor(false)
	out.Reset()
	ui.Checkf(StatusPass, "version", "ok")
	if strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("color disabled but ANSI found: %q", out.String())
	}
}

func TestColorEnvironment(t *testing.T) {
	t.Run("always", func(t *testing.T) {
		t.Setenv("CERTWARDEN_COLOR", "always")
		ui := New(&bytes.Buffer{}, &bytes.Buffer{})
		if !ui.ColorEnabled() {
			t.Fatal("CERTWARDEN_COLOR=always did not enable color")
		}
	})
	t.Run("never", func(t *testing.T) {
		t.Setenv("CERTWARDEN_COLOR", "never")
		ui := New(&bytes.Buffer{}, &bytes.Buffer{})
		if ui.ColorEnabled() {
			t.Fatal("CERTWARDEN_COLOR=never enabled color")
		}
	})
	t.Run("no color wins over auto", func(t *testing.T) {
		t.Setenv("CERTWARDEN_COLOR", "auto")
		t.Setenv("NO_COLOR", "1")
		ui := New(&bytes.Buffer{}, &bytes.Buffer{})
		if ui.ColorEnabled() {
			t.Fatal("NO_COLOR did not disable auto color")
		}
	})
	t.Run("term dumb", func(t *testing.T) {
		t.Setenv("CERTWARDEN_COLOR", "")
		t.Setenv("NO_COLOR", "")
		t.Setenv("TERM", "dumb")
		ui := New(&bytes.Buffer{}, &bytes.Buffer{})
		if ui.ColorEnabled() {
			t.Fatal("TERM=dumb enabled color")
		}
	})
}

func TestBindFlags(t *testing.T) {
	ui, _, _ := newBufferedUI()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(&bytes.Buffer{})
	ui.BindFlags(fs)
	if err := fs.Parse([]string{"--quiet", "--no-color", "--color=always"}); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !ui.Quiet() {
		t.Fatal("--quiet was not applied")
	}
	if !ui.ColorEnabled() {
		t.Fatal("--color=always did not win over --no-color")
	}

	fs = flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(&bytes.Buffer{})
	ui.BindFlags(fs)
	if err := fs.Parse([]string{"--color=rainbow"}); err == nil {
		t.Fatal("--color=rainbow was accepted")
	}
}

func TestParseHandlesHelpSeparatelyFromErrors(t *testing.T) {
	t.Run("help", func(t *testing.T) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(&bytes.Buffer{})
		calls := 0
		fs.Usage = func() { calls++ }
		if err := Parse(fs, []string{"-h"}); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("Parse(-h) = %v, want flag.ErrHelp", err)
		}
		if calls != 1 {
			t.Fatalf("Usage calls = %d, want 1", calls)
		}
	})
	t.Run("parse error does not dump usage", func(t *testing.T) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(&bytes.Buffer{})
		calls := 0
		fs.Usage = func() { calls++ }
		if err := Parse(fs, []string{"--bogus"}); err == nil {
			t.Fatal("Parse accepted an unknown flag")
		}
		if calls != 0 {
			t.Fatalf("Usage calls = %d, want 0", calls)
		}
	})
	t.Run("double dash is not help", func(t *testing.T) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(&bytes.Buffer{})
		calls := 0
		fs.Usage = func() { calls++ }
		if err := Parse(fs, []string{"--", "-h"}); err != nil {
			t.Fatalf("Parse(-- -h): %v", err)
		}
		if calls != 0 {
			t.Fatalf("Usage calls = %d, want 0", calls)
		}
		if got := fs.Args(); len(got) != 1 || got[0] != "-h" {
			t.Fatalf("args = %v, want [-h]", got)
		}
	})
}

func TestHumanBytes(t *testing.T) {
	tests := map[int64]string{
		0:       "0 B",
		1023:    "1023 B",
		1024:    "1.0 KiB",
		1536:    "1.5 KiB",
		1 << 20: "1.0 MiB",
		1 << 30: "1.0 GiB",
	}
	for input, want := range tests {
		if got := HumanBytes(input); got != want {
			t.Errorf("HumanBytes(%d) = %q, want %q", input, got, want)
		}
	}
}

func TestPlural(t *testing.T) {
	if got := Plural(1, "warning", "warnings"); got != "warning" {
		t.Fatalf("Plural(1) = %q", got)
	}
	if got := Plural(0, "warning", "warnings"); got != "warnings" {
		t.Fatalf("Plural(0) = %q", got)
	}
}

func TestStatusLabels(t *testing.T) {
	tests := []struct {
		status Status
		label  string
		short  string
	}{
		{StatusPass, "PASS", "ok"},
		{StatusWarn, "WARN", "warn"},
		{StatusFail, "FAIL", "fail"},
		{StatusInfo, "INFO", "info"},
		{StatusSkip, "SKIP", "skip"},
		{Status(99), "INFO", "info"},
	}
	for _, test := range tests {
		if got := test.status.Label(); got != test.label {
			t.Errorf("Status(%d).Label() = %q, want %q", test.status, got, test.label)
		}
		if got := test.status.Short(); got != test.short {
			t.Errorf("Status(%d).Short() = %q, want %q", test.status, got, test.short)
		}
	}
	if got := VerifyStatus("warning"); got != StatusWarn {
		t.Fatalf("VerifyStatus(warning) = %v", got)
	}
	if got := VerifyStatus("failed"); got != StatusFail {
		t.Fatalf("VerifyStatus(failed) = %v", got)
	}
	if got := VerifyStatus("unknown"); got != StatusInfo {
		t.Fatalf("VerifyStatus(unknown) = %v", got)
	}
}
