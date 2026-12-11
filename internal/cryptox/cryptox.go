// Package cryptox contains key loading, AES-256-GCM private-key encryption,
// X25519 sealed-box bundle encryption, and access-token signing keys.
package cryptox

import (
	"crypto/ed25519"

	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/pkg/protocol"
)

const (
	// PrivateKeyFormat is the on-disk envelope prefix:
	// CW1.<key_id>.<nonce>.<ciphertext>.
	PrivateKeyFormat = "CW1"
	// MasterKeySize is the AES-256 key size.
	MasterKeySize = 32
)

// MasterKey is a versioned 32-byte AES-256-GCM key.
type MasterKey struct {
	ID  string
	Key [MasterKeySize]byte
}

// SigningKey is an Ed25519 access-token signing key identified by kid.
type SigningKey struct {
	KID     string
	Private ed25519.PrivateKey
	Public  ed25519.PublicKey
}

// LoadMasterKey reads a master key from a systemd credential or key file.
func LoadMasterKey(path string) (*MasterKey, error) {
	return nil, errs.ErrNotImplemented
}

// ParseMasterKey decodes a base64 master key with an explicit key id.
func ParseMasterKey(id, encoded string) (*MasterKey, error) {
	return nil, errs.ErrNotImplemented
}

// Encrypt seals a private key with AES-256-GCM and context-bound AAD.
func (m *MasterKey) Encrypt(certID string, version int, plaintext []byte) ([]byte, error) {
	return nil, errs.ErrNotImplemented
}

// Decrypt opens a private key produced by Encrypt.
func (m *MasterKey) Decrypt(certID string, version int, envelope []byte) ([]byte, error) {
	return nil, errs.ErrNotImplemented
}

// SealPrivateKey wraps a PEM private key for one agent X25519 public key.
func SealPrivateKey(recipient [32]byte, privateKeyPEM []byte) ([]byte, error) {
	return nil, errs.ErrNotImplemented
}

// OpenPrivateKey unwraps a sealed private key with the agent X25519 private key.
func OpenPrivateKey(recipient [32]byte, sealed []byte) ([]byte, error) {
	return nil, errs.ErrNotImplemented
}

// BundleDigest computes the canonical bundle digest defined in DESIGN §6.8.
func BundleDigest(b *protocol.Bundle) (string, error) {
	return "", errs.ErrNotImplemented
}

// LoadSigningKey reads an Ed25519 signing key and its kid.
func LoadSigningKey(path string) (*SigningKey, error) {
	return nil, errs.ErrNotImplemented
}

// GenerateSigningKey creates a new Ed25519 access-token signing key.
func GenerateSigningKey() (*SigningKey, error) {
	return nil, errs.ErrNotImplemented
}
