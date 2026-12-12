//go:build windows

package config

import (
	"os"
	"path/filepath"
)

func programDataDir() string {
	if base := os.Getenv("ProgramData"); base != "" {
		return base
	}
	// ProgramData is normally present. Keep a deterministic fallback so tests
	// and stripped-down service accounts still produce an absolute path.
	return `C:\ProgramData`
}

func certwardenDataDir() string {
	return filepath.Join(programDataDir(), "certwarden")
}

// DefaultAgentConfigPath is the machine-wide configuration path on Windows.
func DefaultAgentConfigPath() string {
	return filepath.Join(certwardenDataDir(), "agent.yaml")
}

// DefaultAgentStateDir is the machine-wide state directory on Windows.
func DefaultAgentStateDir() string {
	return filepath.Join(certwardenDataDir(), "agent-state")
}

// DefaultAgentOutputDir is the machine-wide certificate directory on Windows.
func DefaultAgentOutputDir() string {
	return filepath.Join(certwardenDataDir(), "certs")
}
