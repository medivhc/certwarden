// Package orders implements the ACME order worker and manual-DNS pause/resume
// flow.
package orders

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// CreateRequest is the input for a new order.
type CreateRequest struct {
	AccountID      string
	Names          []string
	ChallengeType  protocol.ChallengeType
	DNSProvider    string
	Trigger        model.OrderTrigger
	IdempotencyKey string
}

// Worker drives orders from queued to valid/invalid.
type Worker struct {
	store  store.Store
	issuer acme.Issuer
	dns    *dns.Factory
	now    func() time.Time
}

// NewWorker constructs an order worker.
func NewWorker(s store.Store, issuer acme.Issuer, factory *dns.Factory) *Worker {
	return &Worker{store: s, issuer: issuer, dns: factory, now: time.Now}
}

// Create persists a new queued order.
func (w *Worker) Create(ctx context.Context, req CreateRequest) (*model.Order, error) {
	return nil, errs.ErrNotImplemented
}

// Run processes runnable orders until the context is canceled.
func (w *Worker) Run(ctx context.Context) error {
	return errs.ErrNotImplemented
}

// Process advances one order to its next state.
func (w *Worker) Process(ctx context.Context, orderID string) error {
	return errs.ErrNotImplemented
}

// ContinueManual resumes an order paused in awaiting_dns.
func (w *Worker) ContinueManual(ctx context.Context, orderID string) error {
	return errs.ErrNotImplemented
}

// Cancel marks an order canceled and cleans up challenges.
func (w *Worker) Cancel(ctx context.Context, orderID string) error {
	return errs.ErrNotImplemented
}
