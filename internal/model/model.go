// Package model contains the persisted domain types. The structs mirror the
// SQLite schema in docs/DESIGN.md §5.2; storage-specific conversion belongs in
// internal/store.
package model

import (
	"time"

	"github.com/medivhc/certwarden/pkg/protocol"
)

// OrderTrigger identifies what caused an order to be created.
type OrderTrigger string

const (
	OrderTriggerManual    OrderTrigger = "manual"
	OrderTriggerScheduler OrderTrigger = "scheduler"
	OrderTriggerAgent     OrderTrigger = "agent"
	OrderTriggerARI       OrderTrigger = "ari"
)

// OrderTriggers lists every accepted order trigger. Contract tests use it to
// keep the published enum in step with the handler's validation branches.
var OrderTriggers = []OrderTrigger{
	OrderTriggerManual,
	OrderTriggerScheduler,
	OrderTriggerAgent,
	OrderTriggerARI,
}

// OrderStatus is the ACME order state machine.
type OrderStatus string

const (
	OrderQueued      OrderStatus = "queued"
	OrderAwaitingDNS OrderStatus = "awaiting_dns"
	OrderProcessing  OrderStatus = "processing"
	OrderValid       OrderStatus = "valid"
	OrderInvalid     OrderStatus = "invalid"
	OrderExpired     OrderStatus = "expired"
	OrderCanceled    OrderStatus = "canceled"
)

// OrderStatuses lists every ACME order state in lifecycle order.
var OrderStatuses = []OrderStatus{
	OrderQueued,
	OrderAwaitingDNS,
	OrderProcessing,
	OrderValid,
	OrderInvalid,
	OrderExpired,
	OrderCanceled,
}

// ChallengeStatus is the per-identifier DNS/HTTP challenge state.
type ChallengeStatus string

const (
	ChallengePending   ChallengeStatus = "pending"
	ChallengePresented ChallengeStatus = "presented"
	ChallengeValid     ChallengeStatus = "valid"
	ChallengeInvalid   ChallengeStatus = "invalid"
	ChallengeCleaned   ChallengeStatus = "cleaned"
)

// CertificateStatus is the lifecycle state of a logical certificate.
type CertificateStatus string

const (
	CertificateActive  CertificateStatus = "active"
	CertificateRevoked CertificateStatus = "revoked"
	CertificateExpired CertificateStatus = "expired"
)

// CertificateStatuses lists every persisted certificate lifecycle state.
var CertificateStatuses = []CertificateStatus{
	CertificateActive,
	CertificateRevoked,
	CertificateExpired,
}

// AgentStatus is the lifecycle state of an agent identity.
type AgentStatus string

const (
	AgentActive  AgentStatus = "active"
	AgentRevoked AgentStatus = "revoked"
)

// AgentStatuses lists every persisted agent lifecycle state.
var AgentStatuses = []AgentStatus{
	AgentActive,
	AgentRevoked,
}

// TokenKind distinguishes one-time enrollment tokens from rotating refresh
// tokens.
type TokenKind string

const (
	TokenEnroll  TokenKind = "enroll"
	TokenRefresh TokenKind = "refresh"
)

// RenewalTrigger identifies what caused a renewal attempt.
type RenewalTrigger string

const (
	RenewalTriggerScheduler RenewalTrigger = "scheduler"
	RenewalTriggerAgent     RenewalTrigger = "agent"
	RenewalTriggerManual    RenewalTrigger = "manual"
	RenewalTriggerARI       RenewalTrigger = "ari"
)

// RenewalTriggers lists every renewal trigger.
var RenewalTriggers = []RenewalTrigger{
	RenewalTriggerScheduler,
	RenewalTriggerAgent,
	RenewalTriggerManual,
	RenewalTriggerARI,
}

// RenewalStatus is the renewal state machine.
type RenewalStatus string

const (
	RenewalScheduled RenewalStatus = "scheduled"
	RenewalRunning   RenewalStatus = "running"
	RenewalSucceeded RenewalStatus = "succeeded"
	RenewalFailed    RenewalStatus = "failed"
	RenewalSkipped   RenewalStatus = "skipped"
)

// RenewalStatuses lists every renewal state in lifecycle order.
var RenewalStatuses = []RenewalStatus{
	RenewalScheduled,
	RenewalRunning,
	RenewalSucceeded,
	RenewalFailed,
	RenewalSkipped,
}

// DNSProvider is an encrypted DNS provider configuration.
type DNSProvider struct {
	Name      string
	Kind      string
	ConfigEnc []byte
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Domain maps a domain (or zone apex) to the provider that owns its DNS.
type Domain struct {
	Name        string
	Zone        string
	DNSProvider string
	CreatedAt   time.Time
	Notes       string
}

// ACMEAccount is a registered CA account.
type ACMEAccount struct {
	ID                string
	CAName            string
	DirectoryURL      string
	Email             string
	AccountKeyEncPath string
	KID               string
	Status            string
	CreatedAt         time.Time
}

// Order is an ACME order and its orchestration state.
type Order struct {
	ID             string
	AccountID      string
	Domains        []string
	ChallengeType  protocol.ChallengeType
	Status         OrderStatus
	ACMEOrderURL   string
	Error          string
	Attempts       int
	IdempotencyKey string
	Trigger        OrderTrigger
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// OrderChallenge is one identifier challenge within an order.
type OrderChallenge struct {
	ID               string
	OrderID          string
	Identifier       string
	ChallengeType    protocol.ChallengeType
	DNSProvider      string
	Token            string
	KeyAuthorization string
	TXTName          string
	TXTValue         string
	Status           ChallengeStatus
	Error            string
	ValidatedAt      *time.Time
}

// Certificate is the immutable logical certificate record.
type Certificate struct {
	ID                string
	PrimaryDomain     string
	KeyType           protocol.KeyType
	Issuer            string
	Serial            string
	FingerprintSHA256 string
	NotBefore         time.Time
	NotAfter          time.Time
	Status            CertificateStatus
	CurrentVersion    int
	OrderID           string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	RevokedAt         *time.Time
}

// CertificateName is a normalized SAN entry used for domain lookups.
type CertificateName struct {
	CertificateID string
	Name          string
	IsWildcard    bool
}

// CertificateVersion is one immutable issued certificate/key pair.
type CertificateVersion struct {
	ID                string
	CertificateID     string
	Version           int
	CertPEMPath       string
	ChainPEMPath      string
	FullchainPEMPath  string
	PrivKeyEncPath    string
	KeyWrap           string
	Serial            string
	FingerprintSHA256 string
	NotBefore         time.Time
	NotAfter          time.Time
	IssuedAt          time.Time
	OrderID           string
	IsCurrent         bool
	CreatedAt         time.Time
}

// Agent is a registered distribution client.
type Agent struct {
	ID                  string
	Name                string
	SigningPublicKey    string
	EncryptionPublicKey string
	Status              AgentStatus
	Version             string
	CreatedAt           time.Time
	LastSeenAt          *time.Time
	RevokedAt           *time.Time
}

// AgentDomainGrant authorizes an agent to fetch a domain pattern.
type AgentDomainGrant struct {
	AgentID       string
	DomainPattern string
	CreatedAt     time.Time
	CreatedBy     string
}

// AgentToken stores only the hash of an enrollment or refresh token.
type AgentToken struct {
	ID         string
	AgentID    string
	Kind       TokenKind
	FamilyID   string
	TokenHash  []byte
	ExpiresAt  time.Time
	UsedAt     *time.Time
	RevokedAt  *time.Time
	ReplacedBy string
	CreatedAt  time.Time
}

// AgentReport is an agent's last installation/reload observation.
type AgentReport struct {
	AgentID           string
	CertificateID     string
	Version           int
	FingerprintSHA256 string
	InstalledAt       time.Time
	LastSeenAt        time.Time
	ReloadStatus      string
	ReloadError       string
}

// Renewal is a scheduled certificate renewal.
type Renewal struct {
	ID            string
	CertificateID string
	Trigger       RenewalTrigger
	Status        RenewalStatus
	ScheduledAt   time.Time
	StartedAt     *time.Time
	FinishedAt    *time.Time
	Error         string
	CreatedAt     time.Time
}

// AuditEntry is an append-only administrative audit record.
type AuditEntry struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	Target     string    `json:"target"`
	DetailJSON string    `json:"detail_json"`
	RequestID  string    `json:"request_id,omitempty"`
}

// Setting is a runtime key/value setting such as the active token key id.
type Setting struct {
	Key   string
	Value string
}
