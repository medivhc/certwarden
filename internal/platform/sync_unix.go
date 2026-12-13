//go:build !windows

// Package platform isolates the small set of filesystem operations whose
// semantics differ between Unix-like systems and Windows.
package platform

import (
	"fmt"
	"os"
)

// SyncDir fsyncs a directory so renames survive a crash. Unix filesystems
// support directory fsync; Windows does not expose an equivalent handle.
func SyncDir(path string) error {
	// #nosec G304 -- path is an operator-configured or server-managed location
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open directory %s: %w", path, err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync directory %s: %w", path, err)
	}
	return nil
}
