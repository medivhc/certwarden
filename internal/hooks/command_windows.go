//go:build windows

package hooks

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
)

// commandContext adapts Windows scripting conventions without enabling a
// general-purpose shell. Executables run directly; .bat/.cmd files go through
// cmd.exe; .ps1 files go through PowerShell with a non-interactive profile.
// The command list remains argv-only, so local configuration cannot smuggle
// server-provided text into a shell.
func commandContext(ctx context.Context, argv []string) *exec.Cmd {
	program := strings.ToLower(argv[0])
	switch filepath.Ext(program) {
	case ".bat", ".cmd":
		args := append([]string{"/D", "/C", argv[0]}, argv[1:]...)
		return exec.CommandContext(ctx, "cmd.exe", args...)
	case ".ps1":
		args := append([]string{
			"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-File", argv[0],
		}, argv[1:]...)
		return exec.CommandContext(ctx, "powershell.exe", args...)
	default:
		return exec.CommandContext(ctx, argv[0], argv[1:]...)
	}
}
