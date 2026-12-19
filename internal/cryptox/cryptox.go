// Package cryptox contains key loading, AES-256-GCM private-key encryption,
// X25519 sealed-box bundle encryption, and access-token signing keys.
package cryptox

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/nacl/box"

	"github.com/medivhc/certwarden/pkg/protocol"
)

const (
	// PrivateKeyFormat is the on-disk envelope prefix:
	// CW1.<key_id>.<nonce>.<ciphertext>.
	PrivateKeyFormat = "CW1"
	// MasterKeySize is the AES-256 key size.
	MasterKeySize = 32
	// DefaultMasterKeyID labels keys loaded without an explicit id.
	DefaultMasterKeyID = "v1"
	// KeyWrapAESGCM identifies the private-key wrapping scheme.
	KeyWrapAESGCM = "aes-256-gcm"
	// ConfigEnvelopeFormat identifies an encrypted DNS provider configuration:
	// CC1.<key_id>.<nonce>.<ciphertext>.
	ConfigEnvelopeFormat = "CC1"
)

// Errors returned by the crypto helpers.
var (
	ErrInvalidMasterKey = errors.New("cryptox: invalid master key")
	ErrInvalidEnvelope  = errors.New("cryptox: invalid private key envelope")
	ErrDecrypt          = errors.New("cryptox: decrypt private key")
	ErrSeal             = errors.New("cryptox: seal private key")
	ErrOpen             = errors.New("cryptox: open private key")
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

// LoadMasterKey reads a master key from a systemd credential or key file. The
// file may contain either 32 raw bytes or a base64 encoding of those bytes.
func LoadMasterKey(path string) (*MasterKey, error) {
	// #nosec G304 -- path is an operator-configured or server-managed location
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cryptox: read master key: %w", err)
	}
	data := raw
	if len(data) != MasterKeySize {
		data = bytes.TrimSpace(raw)
	}
	if len(data) == MasterKeySize {
		var key MasterKey
		key.ID = DefaultMasterKeyID
		copy(key.Key[:], data)
		return &key, nil
	}
	key, err := ParseMasterKey(DefaultMasterKeyID, string(data))
	if err != nil {
		return nil, fmt.Errorf("cryptox: load master key %s: %w", path, err)
	}
	return key, nil
}

// ParseMasterKey decodes a base64 master key with an explicit key id.
func ParseMasterKey(id, encoded string) (*MasterKey, error) {
	if id == "" {
		return nil, fmt.Errorf("%w: empty key id", ErrInvalidMasterKey)
	}
	encoded = strings.TrimSpace(encoded)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(encoded)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMasterKey, err)
	}
	if len(raw) != MasterKeySize {
		return nil, fmt.Errorf("%w: got %d bytes, want %d", ErrInvalidMasterKey, len(raw), MasterKeySize)
	}
	key := &MasterKey{ID: id}
	copy(key.Key[:], raw)
	return key, nil
}

func privateKeyAAD(certID string, version int) []byte {
	return []byte(fmt.Sprintf("certwarden:v1:%s:%d:privkey", certID, version))
}

// Encrypt seals a private key with AES-256-GCM and context-bound AAD.
func (m *MasterKey) Encrypt(certID string, version int, plaintext []byte) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: nil master key", ErrInvalidMasterKey)
	}
	if m.ID == "" {
		return nil, fmt.Errorf("%w: empty key id", ErrInvalidMasterKey)
	}
	if certID == "" {
		return nil, fmt.Errorf("cryptox: encrypt: empty certificate id")
	}
	if version <= 0 {
		return nil, fmt.Errorf("cryptox: encrypt: invalid version %d", version)
	}
	block, err := aes.NewCipher(m.Key[:])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMasterKey, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("cryptox: new gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("cryptox: nonce: %w", err)
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, privateKeyAAD(certID, version))
	envelope := strings.Join([]string{
		PrivateKeyFormat,
		m.ID,
		base64.RawURLEncoding.EncodeToString(nonce),
		base64.RawURLEncoding.EncodeToString(ciphertext),
	}, ".")
	return []byte(envelope), nil
}

// Decrypt opens a private key produced by Encrypt.
func (m *MasterKey) Decrypt(certID string, version int, envelope []byte) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: nil master key", ErrInvalidMasterKey)
	}
	parts := strings.Split(string(envelope), ".")
	if len(parts) != 4 || parts[0] != PrivateKeyFormat {
		return nil, fmt.Errorf("%w: malformed envelope", ErrInvalidEnvelope)
	}
	if parts[1] != m.ID {
		return nil, fmt.Errorf("%w: envelope uses key %q, have %q", ErrInvalidEnvelope, parts[1], m.ID)
	}
	nonce, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("%w: nonce: %v", ErrInvalidEnvelope, err)
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return nil, fmt.Errorf("%w: ciphertext: %v", ErrInvalidEnvelope, err)
	}
	block, err := aes.NewCipher(m.Key[:])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMasterKey, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("cryptox: new gcm: %w", err)
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("%w: nonce size %d", ErrInvalidEnvelope, len(nonce))
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, privateKeyAAD(certID, version))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	return plaintext, nil
}

func providerConfigAAD(name, kind string) []byte {
	return []byte(fmt.Sprintf("certwarden:v1:dns-provider:%s:%s:config", name, kind))
}

// EncryptConfig seals a DNS provider configuration with AES-256-GCM. The AAD
// binds the ciphertext to the provider name and kind so an envelope cannot be
// swapped between rows or reinterpreted as another provider implementation.
func (m *MasterKey) EncryptConfig(name, kind string, plaintext []byte) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: nil master key", ErrInvalidMasterKey)
	}
	if m.ID == "" {
		return nil, fmt.Errorf("%w: empty key id", ErrInvalidMasterKey)
	}
	if strings.TrimSpace(name) == "" || strings.TrimSpace(kind) == "" {
		return nil, fmt.Errorf("cryptox: encrypt config: provider name and kind are required")
	}
	if len(plaintext) == 0 {
		return nil, fmt.Errorf("cryptox: encrypt config: empty plaintext")
	}
	block, err := aes.NewCipher(m.Key[:])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMasterKey, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("cryptox: new gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("cryptox: nonce: %w", err)
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, providerConfigAAD(name, kind))
	envelope := strings.Join([]string{
		ConfigEnvelopeFormat,
		m.ID,
		base64.RawURLEncoding.EncodeToString(nonce),
		base64.RawURLEncoding.EncodeToString(ciphertext),
	}, ".")
	return []byte(envelope), nil
}

// DecryptConfig opens an encrypted DNS provider configuration produced by
// EncryptConfig for the same provider name and kind.
func (m *MasterKey) DecryptConfig(name, kind string, envelope []byte) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: nil master key", ErrInvalidMasterKey)
	}
	parts := strings.Split(string(envelope), ".")
	if len(parts) != 4 || parts[0] != ConfigEnvelopeFormat {
		return nil, fmt.Errorf("%w: malformed config envelope", ErrInvalidEnvelope)
	}
	if parts[1] != m.ID {
		return nil, fmt.Errorf("%w: envelope uses key %q, have %q", ErrInvalidEnvelope, parts[1], m.ID)
	}
	nonce, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("%w: nonce: %v", ErrInvalidEnvelope, err)
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return nil, fmt.Errorf("%w: ciphertext: %v", ErrInvalidEnvelope, err)
	}
	block, err := aes.NewCipher(m.Key[:])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMasterKey, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("cryptox: new gcm: %w", err)
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("%w: nonce size %d", ErrInvalidEnvelope, len(nonce))
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, providerConfigAAD(name, kind))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	return plaintext, nil
}

// SealPrivateKey wraps a PEM private key for one agent X25519 public key. The
// output is ephemeral_pk || ciphertext, as produced by nacl/box.
func SealPrivateKey(recipient [32]byte, privateKeyPEM []byte) ([]byte, error) {
	if len(privateKeyPEM) == 0 {
		return nil, fmt.Errorf("%w: empty private key", ErrSeal)
	}
	sealed, err := box.SealAnonymous(nil, privateKeyPEM, &recipient, rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSeal, err)
	}
	return sealed, nil
}

// OpenPrivateKey unwraps a sealed private key with the agent X25519 private key.
func OpenPrivateKey(recipient [32]byte, sealed []byte) ([]byte, error) {
	if len(sealed) == 0 {
		return nil, fmt.Errorf("%w: empty sealed key", ErrOpen)
	}
	public, err := curve25519.X25519(recipient[:], curve25519.Basepoint)
	if err != nil {
		return nil, fmt.Errorf("%w: derive public key: %v", ErrOpen, err)
	}
	var publicKey [32]byte
	copy(publicKey[:], public)
	opened, ok := box.OpenAnonymous(nil, sealed, &publicKey, &recipient)
	if !ok {
		return nil, fmt.Errorf("%w: authentication failed", ErrOpen)
	}
	return opened, nil
}

// canonicalBundle mirrors protocol.Bundle without DigestSHA256. Field order is
// fixed so the JSON encoding is deterministic; agents recompute the same bytes.
type canonicalBundle struct {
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
}

// BundleDigest computes the canonical bundle digest defined in DESIGN §6.8. It
// returns "sha256:<hex>" over the canonical JSON payload, excluding the digest
// field itself.
func BundleDigest(b *protocol.Bundle) (string, error) {
	if b == nil {
		return "", errors.New("cryptox: nil bundle")
	}
	names := append([]string(nil), b.Names...)
	payload, err := json.Marshal(canonicalBundle{
		Schema:            b.Schema,
		CertificateID:     b.CertificateID,
		Version:           b.Version,
		PrimaryDomain:     b.PrimaryDomain,
		Names:             names,
		Issuer:            b.Issuer,
		Serial:            b.Serial,
		NotBefore:         b.NotBefore.UTC(),
		NotAfter:          b.NotAfter.UTC(),
		FingerprintSHA256: b.FingerprintSHA256,
		ChainPEM:          b.ChainPEM,
		FullchainPEM:      b.FullchainPEM,
		SealedPrivateKey:  b.SealedPrivateKey,
		SealedKeyAlg:      b.SealedKeyAlg,
	})
	if err != nil {
		return "", fmt.Errorf("cryptox: marshal bundle: %w", err)
	}
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// GenerateSigningKey creates a new Ed25519 access-token signing key.
func GenerateSigningKey() (*SigningKey, error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("cryptox: generate signing key: %w", err)
	}
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("cryptox: generate kid: %w", err)
	}
	return &SigningKey{
		KID:     "kid_" + hex.EncodeToString(raw),
		Private: private,
		Public:  public,
	}, nil
}

// MarshalSigningKey encodes a signing key as PKCS#8 PEM.
func MarshalSigningKey(key *SigningKey) ([]byte, error) {
	if key == nil || len(key.Private) != ed25519.PrivateKeySize {
		return nil, errors.New("cryptox: invalid signing key")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key.Private)
	if err != nil {
		return nil, fmt.Errorf("cryptox: marshal signing key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// LoadSigningKey reads an Ed25519 signing key and its kid. The kid is the file
// name without the .key suffix.
func LoadSigningKey(path string) (*SigningKey, error) {
	// #nosec G304 -- path is an operator-configured or server-managed location
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cryptox: read signing key: %w", err)
	}
	kid := strings.TrimSuffix(filepath.Base(path), ".key")
	if kid == "" || kid == filepath.Base(path) {
		return nil, errors.New("cryptox: signing key path must end in <kid>.key")
	}
	var private ed25519.PrivateKey
	block, _ := pem.Decode(raw)
	if block != nil {
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("cryptox: parse signing key: %w", err)
		}
		key, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("cryptox: signing key is not Ed25519")
		}
		private = key
	} else {
		switch len(raw) {
		case ed25519.PrivateKeySize:
			private = ed25519.PrivateKey(append([]byte(nil), raw...))
		case ed25519.SeedSize:
			private = ed25519.NewKeyFromSeed(raw)
		default:
			return nil, errors.New("cryptox: unsupported signing key encoding")
		}
	}
	public, ok := private.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("cryptox: signing key has no Ed25519 public key")
	}
	return &SigningKey{KID: kid, Private: private, Public: public}, nil
}
