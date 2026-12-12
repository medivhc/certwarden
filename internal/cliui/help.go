package cliui

import (
	"bytes"
	"flag"
	"strings"
)

// Command is one entry in the root command list.
type Command struct {
	Name     string
	Summary  string
	Skeleton bool
}

// Section groups related commands in the root help.
type Section struct {
	Title    string
	Commands []Command
}

// Root describes the top-level help page for a binary.
type Root struct {
	Binary       string
	Version      string
	Tagline      string
	Usage        []string
	Sections     []Section
	Footer       []string
	Trailer      []string
	TrailerTitle string
}

// Example is one copy-pasteable command with an optional comment.
type Example struct {
	Comment string
	Command string
}

// CommandHelp describes a single command's help page.
type CommandHelp struct {
	Binary      string
	Name        string
	Summary     string
	Usage       []string
	Description []string
	Examples    []Example
	Notes       []string
	Flags       *flag.FlagSet
}

// RenderRoot writes the top-level help page. Command names are aligned across
// every section so the list stays scannable.
func (u *UI) RenderRoot(root Root) {
	title := root.Binary
	if root.Version != "" {
		title += " " + root.Version
	}
	u.Printf("%s\n", u.Bold(title))
	if root.Tagline != "" {
		u.Printf("%s\n", root.Tagline)
	}
	u.Printf("\n%s\n", u.Bold("Usage:"))
	usage := root.Usage
	if len(usage) == 0 {
		usage = []string{root.Binary + " <command> [options]", root.Binary + " help <command>"}
	}
	for _, line := range usage {
		u.Printf("  %s\n", line)
	}

	width := 0
	for _, section := range root.Sections {
		for _, command := range section.Commands {
			if len(command.Name) > width {
				width = len(command.Name)
			}
		}
	}
	if width < 8 {
		width = 8
	}
	if width > 20 {
		width = 20
	}

	for _, section := range root.Sections {
		if len(section.Commands) == 0 {
			continue
		}
		u.Printf("\n%s\n", u.Bold(section.Title+":"))
		for _, command := range section.Commands {
			name := command.Name
			if command.Skeleton {
				name = u.Dim(name)
			} else {
				name = u.Cyan(name)
			}
			padding := ""
			if pad := width - len(command.Name); pad > 0 {
				padding = strings.Repeat(" ", pad)
			}
			u.Printf("  %s%s  %s\n", name, padding, command.Summary)
		}
	}

	if len(root.Footer) > 0 {
		u.Printf("\n%s\n", u.Bold("Global options:"))
		for _, line := range root.Footer {
			u.Printf("  %s\n", line)
		}
	}

	if len(root.Trailer) > 0 {
		title := root.TrailerTitle
		if title == "" {
			title = "Notes"
		}
		u.Printf("\n%s\n", u.Bold(title+":"))
		for _, line := range root.Trailer {
			u.Printf("  %s\n", line)
		}
	}
}

// RenderCommand writes one command's help page, including flags rendered from
// the live flag set so help can never drift away from the parser.
func (u *UI) RenderCommand(help CommandHelp) {
	binary := help.Binary
	if binary == "" {
		binary = "warden-server"
	}
	u.Printf("%s %s\n", u.Bold(binary+" "+help.Name), "— "+help.Summary)
	if len(help.Description) > 0 {
		u.Printf("\n")
		for _, line := range help.Description {
			u.Printf("%s\n", line)
		}
	}

	u.Printf("\n%s\n", u.Bold("Usage:"))
	usage := help.Usage
	if len(usage) == 0 {
		usage = []string{binary + " " + help.Name + " [options]"}
	}
	for _, line := range usage {
		u.Printf("  %s\n", line)
	}

	if help.Flags != nil {
		var flags bytes.Buffer
		old := help.Flags.Output()
		help.Flags.SetOutput(&flags)
		help.Flags.PrintDefaults()
		help.Flags.SetOutput(old)
		if strings.TrimSpace(flags.String()) != "" {
			u.Printf("\n%s\n", u.Bold("Options:"))
			for _, line := range strings.Split(strings.TrimRight(flags.String(), "\n"), "\n") {
				u.Printf("  %s\n", line)
			}
		}
	}

	if len(help.Examples) > 0 {
		u.Printf("\n%s\n", u.Bold("Examples:"))
		for _, example := range help.Examples {
			if example.Comment != "" {
				u.Printf("  %s\n", u.Dim("# "+example.Comment))
			}
			for _, line := range strings.Split(example.Command, "\n") {
				u.Printf("  %s\n", line)
			}
		}
	}

	if len(help.Notes) > 0 {
		u.Printf("\n%s\n", u.Bold("Notes:"))
		for _, note := range help.Notes {
			u.Printf("  %s\n", note)
		}
	}

	u.Printf("\n%s\n", u.Dim("Run '"+binary+" help' for the command list."))
}
