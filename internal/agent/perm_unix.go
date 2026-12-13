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

// checkNotGroupWritable rejects directories that non-owners could modify.
// Certificate directories may be readable by a web server, but a group- or
// world-writable directory would let another local user swap certificate files.
func checkNotGroupWritable(label, path string, info os.FileInfo) error {
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("agent: %s %s is writable by group/other (%o)", label, path, info.Mode().Perm())
	}
	return nil
}
