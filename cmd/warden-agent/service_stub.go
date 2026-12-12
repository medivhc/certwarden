//go:build !windows

package main

import "github.com/medivhc/certwarden/internal/cliui"

// runServiceCommand exists on every platform so the CLI surface is stable, but
// only Windows has a native service control manager.
func runServiceCommand(_ *cliui.UI, _ string, _ []string) error {
	return usageErrHint("Windows only: use systemd or launchd on this platform", "service is only supported on Windows")
}

// maybeRunAsService is a no-op outside Windows.
func maybeRunAsService() (bool, error) { return false, nil }
