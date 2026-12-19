//go:build windows

package hooks

import (
	"context"
	"os/exec"
)

// commandContext adapts Windows scripting conventions without enabling a
// general-purpose shell. Executables run directly; .bat/.cmd files go through
// cmd.exe; .ps1 files go through PowerShell with a non-interactive profile.
// The command list remains argv-only, so local configuration cannot smuggle
// server-provided text into a shell.
func commandContext(ctx context.Context, argv []string) *exec.Cmd {
	name, args := windowsCommandSpec(argv)
	return exec.CommandContext(ctx, name, args...)
}
