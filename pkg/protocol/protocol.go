// Package protocol defines the wire types shared by warden-server and
// warden-agent. It must stay free of internal dependencies so agents can import
// it without pulling in server-only packages.
package protocol

import (
	"fmt"
	"time"
)

const (
	// BundleSchema is the current version of the certificate bundle document.
	BundleSchema = "certwarden.bundle/v1"
	// SealedKeyAlg identifies the X25519 + XSalsa20-Poly1305 sealed-box format.
	SealedKeyAlg = "x25519-xsalsa20-poly1305-sealedbox"
)

// KeyType is the private-key algorithm requested for a certificate.
type KeyType string

const (
	KeyTypeECDSAP256 KeyType = "ecdsa-p256"
	KeyTypeRSA2048   KeyType = "rsa-2048"
	KeyTypeRSA4096   KeyType = "rsa-4096"
)

// ChallengeType is an ACME challenge type.
type ChallengeType string

const (
	ChallengeDNS01     ChallengeType = "dns-01"
	ChallengeHTTP01    ChallengeType = "http-01"
	ChallengeTLSALPN01 ChallengeType = "tls-alpn-01"
)

// ReloadStatus values reported after an agent installs or reloads a
// certificate. The server rejects anything outside this set.
const (
	ReloadOK      = "ok"
	ReloadFailed  = "failed"
	ReloadSkipped = "skipped"
	ReloadPending = "pending"
)

// ReloadStatuses lists every accepted AgentReport.ReloadStatus value.
var ReloadStatuses = []string{ReloadOK, ReloadFailed, ReloadSkipped, ReloadPending}

// ValidReloadStatus reports whether s is an accepted reload outcome.
func ValidReloadStatus(s string) bool {
	for _, status := range ReloadStatuses {
		if s == status {
			return true
		}
	}
	return false
}

// CertificateMeta is the list representation returned to agents. It never
// contains private material.
type CertificateMeta struct {
	ID                string    `json:"id"`
	PrimaryDomain     string    `json:"primary_domain"`
	Names             []string  `json:"names"`
	Issuer            string    `json:"issuer"`
	NotBefore         time.Time `json:"not_before"`
	NotAfter          time.Time `json:"not_after"`
	CurrentVersion    int       `json:"current_version"`
	FingerprintSHA256 string    `json:"fingerprint_sha256"`
	BundleETag        string    `json:"bundle_etag"`
}

// Bundle is the authenticated, optionally encrypted certificate payload
// delivered to an agent.
type Bundle struct {
	Schema            string    `json:"schema"`
	CertificateID     string    `json:"certificate_id"`
	Version           int       `json:"version"`
	PrimaryDomain     string    `json:"primary_domain"`
	Names             []string  `json:"names"`
	Issuer            string    `json:"issuer"`
	Serial            string    `json:"serial"`
	NotBefore         time.Time `json:"not_before"`
	NotAfter          time.Time `json:"not_after"`
	FingerprintSHA256 string    `json:"fingerprint_sha256"`
	ChainPEM          string    `json:"chain_pem"`
	FullchainPEM      string    `json:"fullchain_pem"`
	SealedPrivateKey  string    `json:"sealed_private_key"`
	SealedKeyAlg      string    `json:"sealed_key_alg"`
	DigestSHA256      string    `json:"digest_sha256"`
}

// AgentReport is sent after an agent installs or reloads a certificate.
type AgentReport struct {
	CertificateID     string    `json:"certificate_id"`
	Version           int       `json:"version"`
	FingerprintSHA256 string    `json:"fingerprint_sha256"`
	InstalledAt       time.Time `json:"installed_at"`
	ReloadStatus      string    `json:"reload_status"`
	ReloadError       string    `json:"reload_error"`
}

// HookEvent describes the certificate state passed to local hooks.
type HookEvent struct {
	Type          string    `json:"type"` // validate|issued|renewed|changed|unchanged|rollback
	CertificateID string    `json:"certificate_id"`
	Names         []string  `json:"names"`
	CertPath      string    `json:"cert_path"`
	ChainPath     string    `json:"chain_path"`
	FullchainPath string    `json:"fullchain_path"`
	KeyPath       string    `json:"key_path"`
	Fingerprint   string    `json:"fingerprint"`
	NotAfter      time.Time `json:"not_after"`
	Staging       bool      `json:"staging"`
}

// EnrollRequest is the one-time agent registration payload.
type EnrollRequest struct {
	EnrollToken         string `json:"enroll_token"`
	Name                string `json:"name"`
	AgentVersion        string `json:"agent_version"`
	SigningPublicKey    string `json:"signing_public_key"`
	EncryptionPublicKey string `json:"encryption_public_key"`
}

// EnrollResponse is returned after a successful registration.
type EnrollResponse struct {
	AgentID         string    `json:"agent_id"`
	RefreshToken    string    `json:"refresh_token"`
	AccessToken     string    `json:"access_token"`
	AccessExpiresAt time.Time `json:"access_expires_at"`
	ServerTime      time.Time `json:"server_time"`
}

// RefreshRequest carries the rotating refresh token.
type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

// RefreshResponse contains a rotated refresh token and a fresh access token.
type RefreshResponse struct {
	RefreshToken    string    `json:"refresh_token"`
	AccessToken     string    `json:"access_token"`
	AccessExpiresAt time.Time `json:"access_expires_at"`
	ServerTime      time.Time `json:"server_time"`
}

// RenewRequest asks the server to schedule an early renewal.
type RenewRequest struct {
	Reason string `json:"reason"`
	// DaysLeft is an advisory client hint. Servers must derive remaining
	// lifetime from the stored certificate; it is not a trusted input for
	// cooldown or alert severity decisions.
	DaysLeft int `json:"days_left"`
}

// CertificateList is the response body for GET /v1/agent/certificates.
type CertificateList struct {
	Certificates []CertificateMeta `json:"certificates"`
}

// RenewalResponse is returned for an agent-triggered renewal request.
type RenewalResponse struct {
	RenewalID string `json:"renewal_id,omitempty"`
	Status    string `json:"status"`
}

// Snapshot is the JSON model rendered by the expiry dashboard.
type Snapshot struct {
	GeneratedAt  time.Time  `json:"generated_at"`
	Summary      Summary    `json:"summary"`
	Certificates []CertRow  `json:"certificates"`
	Agents       []AgentRow `json:"agents"`
}

// Summary aggregates certificate states for the dashboard header.
type Summary struct {
	Total    int `json:"total"`
	OK       int `json:"ok"`
	Warning  int `json:"warning"`
	Critical int `json:"critical"`
	Expired  int `json:"expired"`
	Revoked  int `json:"revoked"`
	Drift    int `json:"drift"`
}

// CertRow is one certificate row in the dashboard.
type CertRow struct {
	ID             string            `json:"id"`
	PrimaryDomain  string            `json:"primary_domain"`
	Names          []string          `json:"names"`
	Issuer         string            `json:"issuer"`
	NotAfter       time.Time         `json:"not_after"`
	DaysLeft       int               `json:"days_left"`
	State          string            `json:"state"` // ok|warning|critical|expired|revoked
	CurrentVersion int               `json:"current_version"`
	LastRenewal    *Renewal          `json:"last_renewal,omitempty"`
	Agents         []AgentCertStatus `json:"agents"`
}

// AgentCertStatus reports an agent's view of one certificate.
type AgentCertStatus struct {
	AgentID          string    `json:"agent_id"`
	AgentName        string    `json:"agent_name"`
	LastSeen         time.Time `json:"last_seen"`
	InstalledVersion int       `json:"installed_version"`
	Fingerprint      string    `json:"fingerprint"`
	ReloadStatus     string    `json:"reload_status"`
	ReloadError      string    `json:"reload_error"`
	Drift            bool      `json:"drift"`
}

// AgentRow is one agent row in the dashboard.
type AgentRow struct {
	ID                    string    `json:"id"`
	Name                  string    `json:"name"`
	Version               string    `json:"version"`
	LastSeen              time.Time `json:"last_seen"`
	InstalledCertificates int       `json:"installed_certificates"`
	LastReloadStatus      string    `json:"last_reload_status"`
}

// Renewal is the dashboard representation of a renewal attempt.
type Renewal struct {
	ID          string     `json:"id"`
	Trigger     string     `json:"trigger"`
	Status      string     `json:"status"`
	ScheduledAt time.Time  `json:"scheduled_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// ErrorCode is a stable machine-readable API error code.
type ErrorCode string

const (
	CodeBadRequest         ErrorCode = "bad_request"
	CodeUnauthenticated    ErrorCode = "unauthenticated"
	CodeTokenExpired       ErrorCode = "token_expired"
	CodeBadSignature       ErrorCode = "bad_signature"
	CodeDomainNotGranted   ErrorCode = "domain_not_granted"
	CodeAgentRevoked       ErrorCode = "agent_revoked"
	CodeNotFound           ErrorCode = "not_found"
	CodeMethodNotAllowed   ErrorCode = "method_not_allowed"
	CodeConflict           ErrorCode = "conflict"
	CodeCertificateInvalid ErrorCode = "certificate_invalid"
	CodeRateLimited        ErrorCode = "rate_limited"
	CodeCAUnavailable      ErrorCode = "ca_unavailable"
	CodeDNSUnavailable     ErrorCode = "dns_unavailable"
	CodeInternal           ErrorCode = "internal_error"
)

// APIError is the JSON error envelope returned by the HTTP API.
type APIError struct {
	Code      ErrorCode `json:"code"`
	Message   string    `json:"message"`
	RequestID string    `json:"request_id"`
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.RequestID == "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("%s: %s (request_id=%s)", e.Code, e.Message, e.RequestID)
}
