// Package acme adapts the lego ACME client to certwarden's issuer boundary.
// No other package imports lego directly.
package acme

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// RevocationReason maps to the ACME revocation reason codes.
type RevocationReason int

const (
	RevocationUnspecified          RevocationReason = 0
	RevocationKeyCompromise        RevocationReason = 1
	RevocationCACompromise         RevocationReason = 2
	RevocationAffiliationChanged   RevocationReason = 3
	RevocationSuperseded           RevocationReason = 4
	RevocationCessationOfOperation RevocationReason = 5
)

// IssueRequest is the input to one certificate issuance attempt.
type IssueRequest struct {
	AccountID      string
	Names          []string
	KeyType        protocol.KeyType
	Challenge      protocol.ChallengeType
	DNSProvider    string
	IdempotencyKey string
}

// IssueResult is the in-memory issuance result. PrivateKeyPEM must be encrypted
// or zeroed immediately by the caller.
type IssueResult struct {
	CertPEM       []byte
	ChainPEM      []byte
	FullchainPEM  []byte
	PrivateKeyPEM []byte
	Serial        string
	Fingerprint   string
	NotBefore     time.Time
	NotAfter      time.Time
	ACMEOrderURL  string
	// CAName and AccountID identify the authority and account that produced
	// this result, including when fallback was used.
	CAName    string
	AccountID string
}

// Issuer is the certificate lifecycle boundary used by orders and renewal.
type Issuer interface {
	Issue(ctx context.Context, req IssueRequest) (*IssueResult, error)
	Revoke(ctx context.Context, cert *model.Certificate, reason RevocationReason) error
}

// AccountRequest describes an ACME account to create or reuse.
type AccountRequest struct {
	CAName       string
	DirectoryURL string
	Email        string
	EABKID       string
	EABHMAC      []byte
}

// Account is a registered ACME account.
type Account struct {
	ID           string
	CAName       string
	DirectoryURL string
	Email        string
	KID          string
}

// AccountManager ensures a CA account exists before an order is submitted.
type AccountManager interface {
	EnsureAccount(ctx context.Context, req AccountRequest) (*Account, error)
}
