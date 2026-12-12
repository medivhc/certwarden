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
		summary: "run the agent loop",
		usage:   []string{"warden-agent run [--config FILE]"},
		description: []string{
			"Run the long-lived agent loop: sync certificates, report status,",
			"and invoke reload hooks on the configured interval.",
		},
		examples: []cliui.Example{{
			Comment: "run under systemd with the packaged configuration",
			Command: "warden-agent run --config /etc/certwarden/agent.yaml",
		}},
	},
	"once": {
		summary: "perform one sync cycle",
		usage:   []string{"warden-agent once [--config FILE]"},
		description: []string{
			"Fetch and apply certificates once, then exit. Intended for cron and",
			"one-shot troubleshooting.",
		},
		examples: []cliui.Example{{Command: "warden-agent once --config /etc/certwarden/agent.yaml"}},
	},
	"enroll": {
		summary: "enroll this node with the server",
		usage:   []string{"warden-agent enroll [--config FILE] [--token TOKEN]"},
		description: []string{
			"Exchange a one-time enrollment token for a node identity, refresh token,",
			"and local signing/encryption keys.",
		},
	},
	"doctor": {
		summary: "check local agent configuration and permissions",
		usage:   []string{"warden-agent doctor [--config FILE]"},
		description: []string{
			"Check the agent configuration, key permissions, and server reachability.",
		},
	},
	"status": {
		summary: "print local agent status",
		usage:   []string{"warden-agent status [--config FILE]"},
		description: []string{
			"Print enrollment state and the last installed certificate versions as JSON.",
		},
	},
	"sync": {
		summary: "fetch and apply certificates once",
		usage:   []string{"warden-agent sync [--config FILE]"},
		description: []string{
			"Fetch the current certificate bundle and apply it without starting the loop.",
			"Alias for 'once'.",
		},
	},
	"service": {
		summary: "manage the Windows service",
		usage:   []string{"warden-agent service <install|uninstall|start|stop|status> [--config FILE]"},
		description: []string{
			"Install, remove, start, stop, or inspect the native Windows service.",
			"Service management requires an elevated (Administrator) prompt.",
		},
		examples: []cliui.Example{
			{Comment: "install an auto-start service using the packaged config", Command: "warden-agent service install --config C:\\ProgramData\\certwarden\\agent.yaml"},
			{Command: "warden-agent service status"},
		},
		notes: []string{
			"This command is Windows-only. Linux uses systemd; macOS uses launchd.",
			"The service runs 'warden-agent run' and logs to stdout; redirect or wrap it when a persistent log file is required.",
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
				Title: "Agent lifecycle",
				Commands: []cliui.Command{
					{Name: "run", Summary: "run the agent loop"},
					{Name: "once", Summary: "perform one sync cycle"},
					{Name: "sync", Summary: "fetch and apply certificates once"},
					{Name: "enroll", Summary: "enroll this node with the server"},
					{Name: "status", Summary: "print local agent status"},
					{Name: "doctor", Summary: "check local configuration and permissions"},
				},
			},
			{
				Title: "Platform service",
				Commands: []cliui.Command{
					{Name: "service", Summary: "manage the Windows service"},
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
			"1  command failure",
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
	case "run", "once", "enroll", "doctor", "status", "sync", "service", "version", "help":
		return true
	default:
		return false
	}
}

func agentCommandNames() []string {
	return []string{"doctor", "enroll", "help", "once", "run", "service", "status", "sync", "version"}
}
