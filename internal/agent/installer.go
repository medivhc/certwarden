package agent

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// State is the durable local agent state.
type State struct {
	AgentID      string               `json:"agent_id"`
	RefreshToken string               `json:"refresh_token"`
	AccessExpiry time.Time            `json:"access_expiry"`
	Certificates map[string]CertState `json:"certificates"`
	ClockSkew    time.Duration        `json:"clock_skew"`
}

// CertState records the last successfully installed version of one certificate.
type CertState struct {
	Version     int       `json:"version"`
	Fingerprint string    `json:"fingerprint"`
	InstalledAt time.Time `json:"installed_at"`
	ReloadOK    bool      `json:"reload_ok"`
}

// StateStore persists State with 0600 permissions.
type StateStore struct {
	path string
}

// NewStateStore constructs a state store.
func NewStateStore(path string) *StateStore {
	return &StateStore{path: path}
}

// Load reads the state file, returning an empty state when absent.
func (s *StateStore) Load() (*State, error) {
	return nil, errs.ErrNotImplemented
}

// Save atomically replaces the state file.
func (s *StateStore) Save(state *State) error {
	return errs.ErrNotImplemented
}

// InstallerService implements Installer.
type InstallerService struct {
	cfg config.AgentConfig
	now func() time.Time
}

// NewInstaller constructs a staged installer.
func NewInstaller(cfg config.AgentConfig) *InstallerService {
	return &InstallerService{cfg: cfg, now: time.Now}
}

// Validate implements Installer.
func (i *InstallerService) Validate(ctx context.Context, b *protocol.Bundle) (*InstallPlan, error) {
	return nil, errs.ErrNotImplemented
}

// Apply implements Installer.
func (i *InstallerService) Apply(ctx context.Context, b *protocol.Bundle, p *InstallPlan) (InstallResult, error) {
	return InstallResult{}, errs.ErrNotImplemented
}

// Doctor performs DNS, TLS, Nexus, permission, and clock preflight checks.
type Doctor struct {
	cfg config.AgentConfig
}

// NewDoctor constructs a preflight checker.
func NewDoctor(cfg config.AgentConfig) *Doctor {
	return &Doctor{cfg: cfg}
}

// Check runs all preflight checks.
func (d *Doctor) Check(ctx context.Context) error {
	return errs.ErrNotImplemented
}
