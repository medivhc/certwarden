// Package agent implements the distribution client, local state, staged
// installation, and the sync loop.
package agent

import (
	"context"
	"net/http"
	"time"

	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// DistributionClient is the server API consumed by the agent.
type DistributionClient interface {
	Enroll(ctx context.Context, req protocol.EnrollRequest) (*protocol.EnrollResponse, error)
	Refresh(ctx context.Context, refreshToken string) (*protocol.RefreshResponse, error)
	ListCertificates(ctx context.Context, domain string) ([]protocol.CertificateMeta, error)
	FetchBundle(ctx context.Context, certID, etag string) (*protocol.Bundle, string, error)
	Report(ctx context.Context, report protocol.AgentReport) error
	RequestRenewal(ctx context.Context, certID string, daysLeft int) error
}

// Installer validates and atomically installs a bundle.
type Installer interface {
	Validate(ctx context.Context, b *protocol.Bundle) (*InstallPlan, error)
	Apply(ctx context.Context, b *protocol.Bundle, p *InstallPlan) (InstallResult, error)
}

// HookRunner executes locally configured hooks.
type HookRunner interface {
	Run(ctx context.Context, event protocol.HookEvent) error
}

// InstallPlan is the fully resolved staging/current file layout.
type InstallPlan struct {
	StagingDir    string
	CertPath      string
	ChainPath     string
	FullchainPath string
	KeyPath       string
	MetaPath      string
}

// InstallResult is persisted in local state and reported to the server.
type InstallResult struct {
	Version      int
	Fingerprint  string
	ReloadStatus string
	ReloadError  string
}

// Client is the HTTP DistributionClient.
type Client struct {
	cfg  config.AgentConfig
	http *http.Client
}

// NewClient constructs a distribution client.
func NewClient(cfg config.AgentConfig) *Client {
	return &Client{cfg: cfg, http: &http.Client{Timeout: 30 * time.Second}}
}

// Enroll implements DistributionClient.
func (c *Client) Enroll(ctx context.Context, req protocol.EnrollRequest) (*protocol.EnrollResponse, error) {
	return nil, errs.ErrNotImplemented
}

// Refresh implements DistributionClient.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (*protocol.RefreshResponse, error) {
	return nil, errs.ErrNotImplemented
}

// ListCertificates implements DistributionClient.
func (c *Client) ListCertificates(ctx context.Context, domain string) ([]protocol.CertificateMeta, error) {
	return nil, errs.ErrNotImplemented
}

// FetchBundle implements DistributionClient.
func (c *Client) FetchBundle(ctx context.Context, certID, etag string) (*protocol.Bundle, string, error) {
	return nil, "", errs.ErrNotImplemented
}

// Report implements DistributionClient.
func (c *Client) Report(ctx context.Context, report protocol.AgentReport) error {
	return errs.ErrNotImplemented
}

// RequestRenewal implements DistributionClient.
func (c *Client) RequestRenewal(ctx context.Context, certID string, daysLeft int) error {
	return errs.ErrNotImplemented
}
