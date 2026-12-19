package config

import "path/filepath"

// termuxFallbackBase is Termux's conventional private prefix when neither
// PREFIX nor a usable home directory is available.
const termuxFallbackBase = "/data/data/com.termux/files/usr"

// resolveTermuxBase selects the Termux private data prefix. It is kept free of
// build tags so the precedence rules (PREFIX, then HOME, then the Android
// fallback) can be tested on non-Android hosts.
func resolveTermuxBase(prefix, home string, homeErr error) string {
	if prefix != "" {
		return prefix
	}
	if homeErr == nil && home != "" {
		return filepath.Join(home, ".certwarden")
	}
	return termuxFallbackBase
}
