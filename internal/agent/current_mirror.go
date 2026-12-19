package agent

import (
	"fmt"
	"os"
	"path/filepath"
)

// mirrorCurrentDir copies a version directory into a real current directory.
// Windows uses this because ordinary service accounts cannot create symlinks,
// and Windows cannot atomically replace a non-empty directory. Staging into
// current.tmp first means a failure before the swap leaves the previous current
// directory untouched. The helper has no build tag so the copy/swap behaviour
// is testable on every host.
func mirrorCurrentDir(versionDir, currentDir string) error {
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
