// Package dashboard builds and publishes the static certificate expiry
// dashboard.
package dashboard

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// DataSource is the read-only projection used to build a snapshot.
type DataSource interface {
	ListCertificates(ctx context.Context) ([]*model.Certificate, error)
	ListAgents(ctx context.Context) ([]*model.Agent, error)
	ListRenewals(ctx context.Context, certID string) ([]*model.Renewal, error)
	ListReports(ctx context.Context, certID string) ([]*model.AgentReport, error)
}

// Builder produces a snapshot and its rendered files.
type Builder interface {
	Build(ctx context.Context, now time.Time) (*protocol.Snapshot, error)
	Render(ctx context.Context, s *protocol.Snapshot) (map[string][]byte, error)
}

// Publisher writes rendered dashboard files to a page directory.
type Publisher interface {
	Publish(ctx context.Context, files map[string][]byte) error
}

// Service implements Builder against a DataSource.
type Service struct {
	data DataSource
	now  func() time.Time
}

// NewService constructs a dashboard builder.
func NewService(data DataSource) *Service {
	return &Service{data: data, now: time.Now}
}

// Build implements Builder.
func (s *Service) Build(ctx context.Context, now time.Time) (*protocol.Snapshot, error) {
	return nil, errs.ErrNotImplemented
}

// Render implements Builder.
func (s *Service) Render(ctx context.Context, snapshot *protocol.Snapshot) (map[string][]byte, error) {
	return nil, errs.ErrNotImplemented
}
