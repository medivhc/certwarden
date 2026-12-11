package agent

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/errs"
)

// Runner owns the agent sync loop.
type Runner struct {
	cfg       config.AgentConfig
	client    DistributionClient
	installer Installer
	hooks     HookRunner
	state     *StateStore
	now       func() time.Time
}

// NewRunner constructs the agent sync loop.
func NewRunner(cfg config.AgentConfig, client DistributionClient, installer Installer, hooks HookRunner, state *StateStore) *Runner {
	return &Runner{
		cfg:       cfg,
		client:    client,
		installer: installer,
		hooks:     hooks,
		state:     state,
		now:       time.Now,
	}
}

// Run syncs until the context is canceled, sleeping with jitter between passes.
func (r *Runner) Run(ctx context.Context) error {
	return errs.ErrNotImplemented
}

// Once performs exactly one sync pass.
func (r *Runner) Once(ctx context.Context) error {
	return errs.ErrNotImplemented
}

// Sync performs one end-to-end pass: token refresh, list, fetch, install,
// reload, and report.
func (r *Runner) Sync(ctx context.Context) error {
	return errs.ErrNotImplemented
}
