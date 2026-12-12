//go:build !windows

package hooks

import (
	"context"
	"os/exec"
)

func commandContext(ctx context.Context, argv []string) *exec.Cmd {
	return exec.CommandContext(ctx, argv[0], argv[1:]...)
}
