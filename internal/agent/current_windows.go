//go:build windows

package agent

import (
	"fmt"
	"os"
	"path/filepath"
)

// switchCurrent mirrors the version directory into a real "current" directory
// on Windows. Creating symlinks requires Developer Mode or SeCreateSymbolicLink
// privilege, which a service account normally does not have.
//
// The copy-then-rename sequence is crash-safe: a failure leaves the previous
// current directory in place. Windows cannot atomically replace a non-empty
// directory, so there is a short window between removing the old current and
// renaming the new one; services reading certificates during that window see
// a not-found error. Documented in docs/PLATFORMS.md.
func switchCurrent(versionDir, currentDir string, version int) error {
	_ = version
	tmp := currentDir + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return fmt.Errorf("agent: clear current temp directory: %w", err)
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return fmt.Errorf("agent: create current temp directory: %w", err)
	}
	entries, err := os.ReadDir(versionDir)
	if err != nil {
		return fmt.Errorf("agent: list version directory: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		source := filepath.Join(versionDir, entry.Name())
		data, err := os.ReadFile(source)
		if err != nil {
			return fmt.Errorf("agent: read %s: %w", entry.Name(), err)
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("agent: stat %s: %w", entry.Name(), err)
		}
		if err := writeSynced(filepath.Join(tmp, entry.Name()), data, info.Mode().Perm()); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(currentDir); err != nil {
		return fmt.Errorf("agent: remove previous current directory: %w", err)
	}
	if err := os.Rename(tmp, currentDir); err != nil {
		return fmt.Errorf("agent: switch current directory: %w", err)
	}
	return syncDir(filepath.Dir(currentDir))
}
