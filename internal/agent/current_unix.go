//go:build !windows

package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// switchCurrent atomically points <output>/<cert>/current at the version
// directory with a relative symlink. The temp-link-plus-rename pattern means
// readers never observe a missing or half-written current path.
func switchCurrent(versionDir, currentDir string, version int) error {
	_ = versionDir
	tmpLink := currentDir + ".tmp"
	_ = os.Remove(tmpLink)
	if err := os.Symlink(strconv.Itoa(version), tmpLink); err != nil {
		return fmt.Errorf("agent: create current symlink: %w", err)
	}
	if err := os.Rename(tmpLink, currentDir); err != nil {
		return fmt.Errorf("agent: switch current symlink: %w", err)
	}
	return syncDir(filepath.Dir(currentDir))
}
