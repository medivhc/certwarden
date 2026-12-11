// Package renewal schedules certificate renewal using expiry windows and ARI.
package renewal

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

// Scheduler scans certificates and enqueues renewal work.
type Scheduler struct {
	store  store.Store
	issuer acme.Issuer
	before time.Duration
	now    func() time.Time
}

// NewScheduler constructs a renewal scheduler.
func NewScheduler(s store.Store, issuer acme.Issuer, before time.Duration) *Scheduler {
	return &Scheduler{store: s, issuer: issuer, before: before, now: time.Now}
}

// Run scans until the context is canceled.
func (s *Scheduler) Run(ctx context.Context) error {
	return errs.ErrNotImplemented
}

// Tick performs one scan at the supplied time.
func (s *Scheduler) Tick(ctx context.Context, now time.Time) error {
	return errs.ErrNotImplemented
}

// Schedule creates a renewal row, relying on the partial unique index to avoid
// duplicate active renewals.
func (s *Scheduler) Schedule(ctx context.Context, certID string, trigger model.RenewalTrigger, at time.Time) (*model.Renewal, error) {
	return nil, errs.ErrNotImplemented
}

// RequestFromAgent handles an agent-triggered early renewal request.
func (s *Scheduler) RequestFromAgent(ctx context.Context, certID, agentID, reason string, daysLeft int) (*model.Renewal, error) {
	return nil, errs.ErrNotImplemented
}

// ARIDecision returns the next ARI-recommended renewal time.
func (s *Scheduler) ARIDecision(ctx context.Context, certID string) (time.Time, error) {
	return time.Time{}, errs.ErrNotImplemented
}
