// Package agent implements the distribution client, local state, staged
// installation, and the sync loop.
package agent

import (
	"context"
	"crypto/ed25519"
	"time"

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

// SessionSetter installs a fresh access token after refresh.
type SessionSetter interface {
	SetSession(agentID, accessToken string, signing ed25519.PrivateKey, expires time.Time)
}

// AccessChecker reports whether the in-memory access token is still usable.
type AccessChecker interface {
	HasValidAccess(now time.Time) bool
}

// InstallPlan is the fully resolved staging/current file layout.
type InstallPlan struct {
	CertID        string
	Version       int
	StagingDir    string
	VersionDir    string
	CurrentDir    string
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
