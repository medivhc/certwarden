//go:build !windows && !android

package config

// DefaultAgentConfigPath is the system configuration path on Linux and other
// Unix-like systems.
func DefaultAgentConfigPath() string { return "/etc/certwarden/agent.yaml" }

// DefaultAgentStateDir is the durable agent state directory on Unix.
func DefaultAgentStateDir() string { return "/var/lib/certwarden-agent" }

// DefaultAgentOutputDir is where installed certificates are published on Unix.
func DefaultAgentOutputDir() string { return "/etc/certwarden/certs" }
