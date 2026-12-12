package main

import (
	"flag"

	"github.com/medivhc/certwarden/internal/cliui"
)

type commandSpec struct {
	summary     string
	usage       []string
	description []string
	examples    []cliui.Example
	notes       []string
}

var agentCommandSpecs = map[string]commandSpec{
	"run": {
		summary: "run the agent loop (skeleton)",
		usage:   []string{"warden-agent run [--config FILE]"},
		description: []string{
			"Run the long-lived agent loop: poll the server, renew certificates,",
			"and invoke reload hooks.",
			"This command is a skeleton and currently returns 'not implemented'.",
		},
		examples: []cliui.Example{{
			Comment: "run under systemd with the packaged configuration",
			Command: "warden-agent run --config /etc/certwarden/agent.yaml",
		}},
	},
	"once": {
		summary: "perform one sync cycle (skeleton)",
		usage:   []string{"warden-agent once [--config FILE]"},
		description: []string{
			"Fetch and apply certificates once, then exit. Intended for cron and",
			"one-shot troubleshooting.",
			"This command is a skeleton and currently returns 'not implemented'.",
		},
		examples: []cliui.Example{{Command: "warden-agent once --config /etc/certwarden/agent.yaml"}},
	},
	"enroll": {
		summary: "enroll this node with the server (skeleton)",
		usage:   []string{"warden-agent enroll [--config FILE]"},
		description: []string{
			"Exchange an enrollment token for a node identity and store it locally.",
			"This command is a skeleton and currently returns 'not implemented'.",
		},
	},
	"doctor": {
		summary: "check local agent configuration and permissions (skeleton)",
		usage:   []string{"warden-agent doctor [--config FILE]"},
		description: []string{
			"Check the agent configuration, key permissions, and server reachability.",
			"This command is a skeleton and currently returns 'not implemented'.",
		},
	},
	"status": {
		summary: "print local agent status (skeleton)",
		usage:   []string{"warden-agent status [--config FILE]"},
		description: []string{
			"Print the last sync result and the next scheduled check.",
			"This command is a skeleton and currently returns 'not implemented'.",
		},
	},
	"sync": {
		summary: "fetch and apply certificates once (skeleton)",
		usage:   []string{"warden-agent sync [--config FILE]"},
		description: []string{
			"Fetch the current certificate bundle and apply it without starting the loop.",
			"This command is a skeleton and currently returns 'not implemented'.",
		},
	},
	"version": {
		summary: "print the build version",
		usage:   []string{"warden-agent version", "warden-agent --version"},
		description: []string{
			"Print the version injected at build time with -ldflags.",
		},
		examples: []cliui.Example{{Command: "warden-agent version"}},
	},
	"help": {
		summary: "show help for a command",
		usage:   []string{"warden-agent help [command]"},
		description: []string{
			"Print the command overview, or the full usage, flags, and examples for one command.",
		},
		examples: []cliui.Example{
			{Command: "warden-agent help"},
			{Command: "warden-agent help run"},
		},
	},
}

func agentRootHelp(v string) cliui.Root {
	return cliui.Root{
		Binary:  prog,
		Version: v,
		Tagline: "Certificate distribution client for certwarden nodes.",
		Sections: []cliui.Section{
			{
				Title: "Agent lifecycle (skeleton)",
				Commands: []cliui.Command{
					{Name: "run", Summary: "run the agent loop", Skeleton: true},
					{Name: "once", Summary: "perform one sync cycle", Skeleton: true},
					{Name: "sync", Summary: "fetch and apply certificates once", Skeleton: true},
					{Name: "enroll", Summary: "enroll this node with the server", Skeleton: true},
					{Name: "status", Summary: "print local agent status", Skeleton: true},
					{Name: "doctor", Summary: "check local configuration and permissions", Skeleton: true},
				},
			},
			{
				Title: "Utility",
				Commands: []cliui.Command{
					{Name: "version", Summary: "print the build version"},
					{Name: "help", Summary: "show help for a command"},
				},
			},
		},
		Footer: []string{
			"-q, --quiet       suppress progress messages on stderr",
			"    --no-color    disable color output (also honors NO_COLOR)",
			"    --color MODE  auto, always, or never (or CERTWARDEN_COLOR=MODE)",
		},
		TrailerTitle: "Exit codes",
		Trailer: []string{
			"0  success",
			"1  command failure (including skeleton commands)",
			"2  usage error (unknown command, missing flag, extra argument)",
		},
	}
}

func agentCommandHelp(name string, fs *flag.FlagSet) cliui.CommandHelp {
	spec, ok := agentCommandSpecs[name]
	if !ok {
		spec = commandSpec{
			summary: "run " + name,
			usage:   []string{prog + " " + name + " [options]"},
		}
	}
	return cliui.CommandHelp{
		Binary:      prog,
		Name:        name,
		Summary:     spec.summary,
		Usage:       spec.usage,
		Description: spec.description,
		Examples:    spec.examples,
		Notes:       spec.notes,
		Flags:       fs,
	}
}

func isKnownCommand(name string) bool {
	switch name {
	case "run", "once", "enroll", "doctor", "status", "sync", "version", "help":
		return true
	default:
		return false
	}
}

func agentCommandNames() []string {
	return []string{"doctor", "enroll", "help", "once", "run", "status", "sync", "version"}
}
