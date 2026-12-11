package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/model"
)

// SQLiteStore is the production Store implementation. W-02 only fixes the
// constructor and method set; queries and migrations arrive in a later work
// package.
type SQLiteStore struct {
	db *sql.DB
}

// Open prepares a SQLite store rooted at path. The caller owns Close.
func Open(path string) (*SQLiteStore, error) {
	return nil, errs.ErrNotImplemented
}

// Close releases the underlying database handle.
func (s *SQLiteStore) Close() error {
	return errs.ErrNotImplemented
}

// Migrate applies embedded schema migrations.
func (s *SQLiteStore) Migrate(ctx context.Context) error {
	return errs.ErrNotImplemented
}

// CreateOrder implements Store.
func (s *SQLiteStore) CreateOrder(ctx context.Context, o *model.Order) error {
	return errs.ErrNotImplemented
}

// UpdateOrder implements Store.
func (s *SQLiteStore) UpdateOrder(ctx context.Context, o *model.Order) error {
	return errs.ErrNotImplemented
}

// GetOrder implements Store.
func (s *SQLiteStore) GetOrder(ctx context.Context, id string) (*model.Order, error) {
	return nil, errs.ErrNotImplemented
}

// ListRunnableOrders implements Store.
func (s *SQLiteStore) ListRunnableOrders(ctx context.Context, limit int) ([]*model.Order, error) {
	return nil, errs.ErrNotImplemented
}

// SaveVersion implements Store.
func (s *SQLiteStore) SaveVersion(ctx context.Context, v *model.CertificateVersion) (*model.Certificate, error) {
	return nil, errs.ErrNotImplemented
}

// GetCertificate implements Store.
func (s *SQLiteStore) GetCertificate(ctx context.Context, id string) (*model.Certificate, error) {
	return nil, errs.ErrNotImplemented
}

// GetCurrentVersion implements Store.
func (s *SQLiteStore) GetCurrentVersion(ctx context.Context, certID string) (*model.CertificateVersion, error) {
	return nil, errs.ErrNotImplemented
}

// FindCertificatesForName implements Store.
func (s *SQLiteStore) FindCertificatesForName(ctx context.Context, name string) ([]*model.Certificate, error) {
	return nil, errs.ErrNotImplemented
}

// ListExpiring implements Store.
func (s *SQLiteStore) ListExpiring(ctx context.Context, before time.Time) ([]*model.Certificate, error) {
	return nil, errs.ErrNotImplemented
}

// CreateAgent implements Store.
func (s *SQLiteStore) CreateAgent(ctx context.Context, a *model.Agent) error {
	return errs.ErrNotImplemented
}

// GetAgent implements Store.
func (s *SQLiteStore) GetAgent(ctx context.Context, id string) (*model.Agent, error) {
	return nil, errs.ErrNotImplemented
}

// ListGrants implements Store.
func (s *SQLiteStore) ListGrants(ctx context.Context, agentID string) ([]string, error) {
	return nil, errs.ErrNotImplemented
}

// UseEnrollToken implements Store.
func (s *SQLiteStore) UseEnrollToken(ctx context.Context, hash []byte, now time.Time) (*model.Agent, error) {
	return nil, errs.ErrNotImplemented
}

// RotateRefreshToken implements Store.
func (s *SQLiteStore) RotateRefreshToken(ctx context.Context, oldHash, newHash []byte, now time.Time) (*model.Agent, error) {
	return nil, errs.ErrNotImplemented
}

// RecordReport implements Store.
func (s *SQLiteStore) RecordReport(ctx context.Context, r *model.AgentReport) error {
	return errs.ErrNotImplemented
}
