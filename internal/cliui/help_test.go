package cliui

import (
	"bytes"
	"flag"
	"strings"
	"testing"
)

func TestRenderRootGroupsAndAlignsCommands(t *testing.T) {
	ui, out, _ := newBufferedUI()
	ui.RenderRoot(Root{
		Binary:  "warden-server",
		Version: "v0.8.0",
		Tagline: "central certificate service",
		Sections: []Section{
			{
				Title: "Core commands",
				Commands: []Command{
					{Name: "migrate", Summary: "create or upgrade the schema"},
					{Name: "version", Summary: "print the build version"},
				},
			},
			{
				Title: "Backup and recovery",
				Commands: []Command{
					{Name: "restore-drill", Summary: "restore into a temporary directory"},
					{Name: "serve", Summary: "run the HTTP server", Skeleton: true},
				},
			},
		},
		Footer: []string{"-q, --quiet   suppress progress", "--no-color    disable color"},
	})

	got := out.String()
	for _, want := range []string{
		"warden-server v0.8.0",
		"central certificate service",
		"Usage:",
		"Core commands:",
		"Backup and recovery:",
		"migrate",
		"restore-drill",
		"Global options:",
		"-q, --quiet",
		"--no-color",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("root help missing %q:\n%s", want, got)
		}
	}
	migrateLine := lineContaining(got, "migrate")
	versionLine := lineContaining(got, "version")
	if strings.Index(migrateLine, "create") != strings.Index(versionLine, "print") {
		t.Errorf("command summaries are not aligned:\n%q\n%q", migrateLine, versionLine)
	}
	if strings.Contains(got, "\x1b[") {
		t.Fatalf("color disabled but ANSI found: %q", got)
	}
}

func TestRenderRootColorizesCommandNames(t *testing.T) {
	ui, out, _ := newBufferedUI()
	ui.SetColor(true)
	ui.RenderRoot(Root{
		Binary: "warden-agent",
		Sections: []Section{{
			Title: "Commands",
			Commands: []Command{
				{Name: "version", Summary: "print the build version"},
				{Name: "run", Summary: "run the agent loop", Skeleton: true},
			},
		}},
	})
	got := out.String()
	if !strings.Contains(got, ansiCyan) {
		t.Fatalf("implemented command is not cyan: %q", got)
	}
	if !strings.Contains(got, ansiDim) {
		t.Fatalf("skeleton command is not dim: %q", got)
	}
}

func TestRenderCommandIncludesFlagsAndExamples(t *testing.T) {
	ui, out, _ := newBufferedUI()
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(&bytes.Buffer{})
	outPath := fs.String("out", "", "output .tar.gz path")
	fs.String("data-dir", "/var/lib/certwarden", "data directory")
	ui.BindFlags(fs)

	ui.RenderCommand(CommandHelp{
		Binary:  "warden-server",
		Name:    "backup",
		Summary: "create a consistent backup archive",
		Usage: []string{
			"warden-server backup --out FILE [--data-dir DIR]",
		},
		Description: []string{"Creates a consistent SQLite snapshot.", "The master key is never included."},
		Flags:       fs,
		Examples: []Example{
			{Comment: "write a backup", Command: "warden-server backup --out /tmp/certwarden.tar.gz"},
		},
		Notes: []string{"The archive excludes the master key."},
	})
	_ = outPath

	got := out.String()
	for _, want := range []string{
		"warden-server backup",
		"create a consistent backup archive",
		"Creates a consistent SQLite snapshot.",
		"The master key is never included.",
		"Usage:",
		"warden-server backup --out FILE [--data-dir DIR]",
		"Options:",
		"-out string",
		"output .tar.gz path",
		"-data-dir string",
		"-quiet",
		"-no-color",
		"Examples:",
		"# write a backup",
		"warden-server backup --out /tmp/certwarden.tar.gz",
		"Notes:",
		"The archive excludes the master key.",
		"Run 'warden-server help' for the command list.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("command help missing %q:\n%s", want, got)
		}
	}
}

func TestRenderCommandWithoutFlags(t *testing.T) {
	ui, out, _ := newBufferedUI()
	ui.RenderCommand(CommandHelp{
		Binary:  "warden-server",
		Name:    "help",
		Summary: "show help",
	})
	got := out.String()
	if !strings.Contains(got, "warden-server help") || !strings.Contains(got, "Usage:") {
		t.Fatalf("minimal help output = %q", got)
	}
	if strings.Contains(got, "Options:") {
		t.Fatalf("minimal help has an empty Options section: %q", got)
	}
}

func lineContaining(text, needle string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	return ""
}
