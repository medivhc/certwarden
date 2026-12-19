//go:build windows

package agent

// switchCurrent mirrors the version directory into a real "current" directory
// on Windows. Creating symlinks requires Developer Mode or SeCreateSymbolicLink
// privilege, which a service account normally does not have.
//
// The copy-then-rename sequence is crash-safe: a failure leaves the previous
// current directory in place. Windows cannot atomically replace a non-empty
// directory, so there is a short window between removing the old current and
// renaming the new one; services reading certificates during that window see a
// not-found error. Documented in docs/PLATFORMS.md.
func switchCurrent(versionDir, currentDir string, version int) error {
	_ = version
	return mirrorCurrentDir(versionDir, currentDir)
}
