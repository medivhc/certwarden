// Package store defines the persistence boundary for certwarden. The SQLite
// implementation lives in sqlite.go.
package store

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/model"
)

// Store is the persistence interface used by server components.
type Store interface {
	// Orders
	CreateOrder(ctx context.Context, o *model.Order) error
	UpdateOrder(ctx context.Context, o *model.Order) error
	GetOrder(ctx context.Context, id string) (*model.Order, error)
	ListRunnableOrders(ctx context.Context, limit int) ([]*model.Order, error)

	// Certificates
	SaveVersion(ctx context.Context, v *model.CertificateVersion) (*model.Certificate, error)
	GetCertificate(ctx context.Context, id string) (*model.Certificate, error)
	GetCurrentVersion(ctx context.Context, certID string) (*model.CertificateVersion, error)
	FindCertificatesForName(ctx context.Context, name string) ([]*model.Certificate, error)
	ListExpiring(ctx context.Context, before time.Time) ([]*model.Certificate, error)

	// Agents
	CreateAgent(ctx context.Context, a *model.Agent) error
	GetAgent(ctx context.Context, id string) (*model.Agent, error)
	ListGrants(ctx context.Context, agentID string) ([]string, error)
	UseEnrollToken(ctx context.Context, hash []byte, now time.Time) (*model.Agent, error)
	RotateRefreshToken(ctx context.Context, oldHash, newHash []byte, now time.Time) (*model.Agent, error)
	RecordReport(ctx context.Context, r *model.AgentReport) error
}
