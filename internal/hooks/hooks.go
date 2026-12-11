// Package hooks executes local, argv-only certificate lifecycle hooks.
package hooks

import (
	"context"
	"log/slog"

	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// Runner executes configured hooks in declaration order.
type Runner struct {
	hooks  []config.HookConfig
	logger *slog.Logger
}

// NewRunner constructs a hook runner.
func NewRunner(hooks []config.HookConfig, logger *slog.Logger) *Runner {
	return &Runner{hooks: hooks, logger: logger}
}

// Run executes every hook whose on list contains event.Type.
func (r *Runner) Run(ctx context.Context, event protocol.HookEvent) error {
	return errs.ErrNotImplemented
}

// RunEvent is an explicit alias used by callers that only need the event name.
func (r *Runner) RunEvent(ctx context.Context, eventType string, event protocol.HookEvent) error {
	event.Type = eventType
	return r.Run(ctx, event)
}
