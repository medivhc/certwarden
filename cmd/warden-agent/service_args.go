package main

import (
	"strings"

	"github.com/medivhc/certwarden/internal/config"
)

// serviceConfigPath extracts --config from the arguments recorded by the
// Windows service manager. It lives outside the windows-tagged file so the
// parsing rules are exercised by the normal cross-platform test run too.
func serviceConfigPath(args []string) string {
	for i, arg := range args {
		if strings.HasPrefix(arg, "--config=") {
			return strings.TrimPrefix(arg, "--config=")
		}
		if arg == "--config" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return config.DefaultAgentConfigPath()
}

// hasFlag reports whether args contains an exact flag token.
func hasFlag(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}
