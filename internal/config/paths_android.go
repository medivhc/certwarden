//go:build android

package config

import (
	"os"
	"path/filepath"
)

// Termux sets PREFIX to its private package prefix (for example
// /data/data/com.termux/files/usr). Keeping agent files there means an
// unprivileged Termux install works without root or Android storage grants.
func termuxBase() string {
	if prefix := os.Getenv("PREFIX"); prefix != "" {
		return prefix
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".certwarden")
	}
	return "/data/data/com.termux/files/usr"
}

// DefaultAgentConfigPath is the Termux-friendly configuration path.
func DefaultAgentConfigPath() string {
	return filepath.Join(termuxBase(), "etc", "certwarden", "agent.yaml")
}

// DefaultAgentStateDir is the Termux-friendly state directory.
func DefaultAgentStateDir() string {
	return filepath.Join(termuxBase(), "var", "lib", "certwarden-agent")
}

// DefaultAgentOutputDir is the Termux-friendly certificate directory.
func DefaultAgentOutputDir() string {
	return filepath.Join(termuxBase(), "etc", "certwarden", "certs")
}
