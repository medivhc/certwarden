//go:build windows

// Package platform isolates the small set of filesystem operations whose
// semantics differ between Unix-like systems and Windows.
package platform

// SyncDir is a no-op on Windows. The Win32 API has no portable directory
// fsync, and opening a directory with os.Open usually fails with access
// denied. Certificate writes still fsync the files themselves.
func SyncDir(string) error { return nil }
