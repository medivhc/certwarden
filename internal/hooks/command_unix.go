//go:build !windows

package hooks

import (
	"context"
	"os/exec"
)

func commandContext(ctx context.Context, argv []string) *exec.Cmd {
	// #nosec G204 -- command is an operator-configured hook or DNS helper
	return exec.CommandContext(ctx, argv[0], argv[1:]...)
}
