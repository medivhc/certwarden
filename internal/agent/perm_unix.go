//go:build !windows

package agent

import (
	"fmt"
	"os"
)

// checkPrivateDir enforces owner-only mode bits on Unix. Windows ignores these
// bits in favour of ACLs, so perm_windows.go supplies a no-op instead.
func checkPrivateDir(path string, info os.FileInfo) error {
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("agent: state_dir %s is accessible by group/other (%o)", path, info.Mode().Perm())
	}
	return nil
}
