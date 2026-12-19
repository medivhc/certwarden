// Package store defines the persistence boundary for certwarden. The SQLite
// implementation lives in sqlite.go.
package store

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/model"
)

// CertificateVersionInput couples a new immutable version with the logical
// certificate metadata required when the certificate is first created.
type CertificateVersionInput struct {
	Certificate *model.Certificate
	Names       []string
	Version     *model.CertificateVersion
}

// Store is the persistence interface used by server components.
type Store interface {
	// Health
	Ping(ctx context.Context) error

	// Accounts
	CreateAccount(ctx context.Context, a *model.ACMEAccount) error
	GetAccount(ctx context.Context, id string) (*model.ACMEAccount, error)
	FindAccountByCAEmail(ctx context.Context, caName, email string) (*model.ACMEAccount, error)
	UpdateAccount(ctx context.Context, a *model.ACMEAccount) error

	// Orders
	CreateOrder(ctx context.Context, o *model.Order) error
	UpdateOrder(ctx context.Context, o *model.Order) error
	GetOrder(ctx context.Context, id string) (*model.Order, error)
	ListRunnableOrders(ctx context.Context, limit int) ([]*model.Order, error)

	// Certificates
	SaveCertificateVersion(ctx context.Context, in CertificateVersionInput) (*model.Certificate, error)
	SaveVersion(ctx context.Context, v *model.CertificateVersion) (*model.Certificate, error)
	GetCertificate(ctx context.Context, id string) (*model.Certificate, error)
	GetCurrentVersion(ctx context.Context, certID string) (*model.CertificateVersion, error)
	ListVersions(ctx context.Context, certID string) ([]*model.CertificateVersion, error)
	DeleteVersion(ctx context.Context, versionID string) error
	ListCertificateNames(ctx context.Context, certID string) ([]string, error)
	SetCertificateStatus(ctx context.Context, certID string, status model.CertificateStatus, revokedAt *time.Time) error
	FindCertificatesForName(ctx context.Context, name string) ([]*model.Certificate, error)
	ListExpiring(ctx context.Context, before time.Time) ([]*model.Certificate, error)
	ListCertificates(ctx context.Context) ([]*model.Certificate, error)

	// Renewals
	CreateRenewal(ctx context.Context, r *model.Renewal) error
	UpdateRenewal(ctx context.Context, r *model.Renewal) error
	GetRenewal(ctx context.Context, id string) (*model.Renewal, error)
	GetActiveRenewal(ctx context.Context, certID string) (*model.Renewal, error)
	ListDueRenewals(ctx context.Context, before time.Time, limit int) ([]*model.Renewal, error)
	ListRenewals(ctx context.Context, certID string) ([]*model.Renewal, error)

	// Agents
	CreateAgent(ctx context.Context, a *model.Agent) error
	GetAgent(ctx context.Context, id string) (*model.Agent, error)
	ListAgents(ctx context.Context) ([]*model.Agent, error)
	SetAgentKeys(ctx context.Context, id, signingPublicKey, encryptionPublicKey, version string, now time.Time) error
	TouchAgent(ctx context.Context, id string, now time.Time) error
	RevokeAgent(ctx context.Context, id string, now time.Time) error
	CreateGrant(ctx context.Context, g *model.AgentDomainGrant) error
	ReplaceGrants(ctx context.Context, agentID string, patterns []string, createdBy string, now time.Time) error
	ListGrants(ctx context.Context, agentID string) ([]string, error)
	CreateToken(ctx context.Context, t *model.AgentToken) error
	UseEnrollToken(ctx context.Context, hash []byte, expectedName string, now time.Time) (*model.Agent, error)
	RotateRefreshToken(ctx context.Context, oldHash, newHash []byte, now time.Time) (*model.Agent, error)
	RecordReport(ctx context.Context, r *model.AgentReport) error
	ListReports(ctx context.Context, certID string) ([]*model.AgentReport, error)

	// DNS providers and domains
	UpsertDNSProvider(ctx context.Context, p *model.DNSProvider) error
	GetDNSProvider(ctx context.Context, name string) (*model.DNSProvider, error)
	ListDNSProviders(ctx context.Context) ([]*model.DNSProvider, error)
	UpsertDomain(ctx context.Context, d *model.Domain) error
	GetDomain(ctx context.Context, name string) (*model.Domain, error)
	ListDomains(ctx context.Context) ([]*model.Domain, error)

	// Audit
	RecordAudit(ctx context.Context, e *model.AuditEntry) error
	ListAudit(ctx context.Context, filter AuditFilter) ([]*model.AuditEntry, error)
	ExportAudit(ctx context.Context, filter AuditFilter, fn func(*model.AuditEntry) error) error
	CountAuditBefore(ctx context.Context, cutoff time.Time) (int, error)
	PruneAudit(ctx context.Context, cutoff time.Time) (int, error)

	// Alert lifecycle
	GetAlert(ctx context.Context, key string) (*alerts.Alert, error)
	ListAlerts(ctx context.Context, match alerts.Match) ([]alerts.Alert, error)
	PutAlert(ctx context.Context, alert alerts.Alert) error
	ListSilences(ctx context.Context, now time.Time) ([]alerts.Silence, error)
	PutSilence(ctx context.Context, silence alerts.Silence) error
	DeleteSilence(ctx context.Context, id string) error
	DeleteExpiredSilences(ctx context.Context, now time.Time) error
	PruneAlerts(ctx context.Context, before time.Time) error
}

// AuditFilter narrows ListAudit results. Zero values mean "no constraint";
// Since is inclusive and Until is exclusive.
type AuditFilter struct {
	Since  time.Time
	Until  time.Time
	Actor  string
	Action string
	Target string
	Limit  int
}
