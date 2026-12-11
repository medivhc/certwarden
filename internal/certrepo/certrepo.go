// Package certrepo owns certificate version persistence: validation, private-key
// encryption, file layout, and atomic current-version switching.
package certrepo

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// IssueMeta describes the logical certificate that receives a new version.
type IssueMeta struct {
	PrimaryDomain string
	Names         []string
	KeyType       protocol.KeyType
	OrderID       string
}

// Service stores issued certificates and serves current versions.
type Service struct {
	store   store.Store
	master  *cryptox.MasterKey
	dataDir string
	now     func() time.Time
}

// NewService constructs a certificate repository service.
func NewService(s store.Store, master *cryptox.MasterKey, dataDir string) *Service {
	return &Service{store: s, master: master, dataDir: dataDir, now: time.Now}
}

// SaveIssued validates an issuance result, encrypts the key, writes immutable
// files, and switches the current version in one transaction.
func (s *Service) SaveIssued(ctx context.Context, result *acme.IssueResult, meta IssueMeta) (*model.Certificate, error) {
	return nil, errs.ErrNotImplemented
}

// Get returns a logical certificate.
func (s *Service) Get(ctx context.Context, certID string) (*model.Certificate, error) {
	return nil, errs.ErrNotImplemented
}

// CurrentVersion returns the current immutable version.
func (s *Service) CurrentVersion(ctx context.Context, certID string) (*model.CertificateVersion, error) {
	return nil, errs.ErrNotImplemented
}

// FindForName returns active certificates whose SANs cover name.
func (s *Service) FindForName(ctx context.Context, name string) ([]*model.Certificate, error) {
	return nil, errs.ErrNotImplemented
}

// ListExpiring returns active certificates expiring before the cutoff.
func (s *Service) ListExpiring(ctx context.Context, before time.Time) ([]*model.Certificate, error) {
	return nil, errs.ErrNotImplemented
}

// GC removes old versions according to the retention policy.
func (s *Service) GC(ctx context.Context, certID string, keep int) error {
	return errs.ErrNotImplemented
}
