//go:build windows

package agent

import "os"

// checkPrivateDir is intentionally a no-op on Windows. os.FileMode only carries
// a synthetic read-only flag there; effective access is controlled by NTFS
// ACLs, which the installer tightens to SYSTEM/Administrators. See
// docs/PLATFORMS.md §3.3.
func checkPrivateDir(string, os.FileInfo) error { return nil }
