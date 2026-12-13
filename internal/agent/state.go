package agent

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/medivhc/certwarden/internal/platform"
	"golang.org/x/crypto/curve25519"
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
	BundleETag  string    `json:"bundle_etag"`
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
	state := &State{Certificates: map[string]CertState{}}
	if s == nil || s.path == "" {
		return nil, fmt.Errorf("agent: state path is not configured")
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return state, nil
		}
		return nil, fmt.Errorf("agent: read state: %w", err)
	}
	if len(data) == 0 {
		return state, nil
	}
	if err := json.Unmarshal(data, state); err != nil {
		return nil, fmt.Errorf("agent: parse state: %w", err)
	}
	if state.Certificates == nil {
		state.Certificates = map[string]CertState{}
	}
	return state, nil
}

// Save atomically replaces the state file.
func (s *StateStore) Save(state *State) error {
	if s == nil || s.path == "" {
		return fmt.Errorf("agent: state path is not configured")
	}
	if state == nil {
		state = &State{Certificates: map[string]CertState{}}
	}
	if state.Certificates == nil {
		state.Certificates = map[string]CertState{}
	}
	// #nosec G117 -- 0600 agent state file is the intended destination for tokens
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("agent: encode state: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("agent: create state directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".state-*")
	if err != nil {
		return fmt.Errorf("agent: create state temp file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agent: chmod state: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agent: write state: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agent: sync state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("agent: close state: %w", err)
	}
	if err := os.Rename(name, s.path); err != nil {
		return fmt.Errorf("agent: replace state: %w", err)
	}
	return syncDir(filepath.Dir(s.path))
}

// Keys holds the agent's proof-of-possession and bundle-encryption keys.
type Keys struct {
	Signing    ed25519.PrivateKey
	Encryption [32]byte
}

// SigningPublicPEM returns the PEM public key sent at enrollment.
func (k *Keys) SigningPublicPEM() (string, error) {
	if k == nil || len(k.Signing) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("agent: signing key is not configured")
	}
	pub, ok := k.Signing.Public().(ed25519.PublicKey)
	if !ok {
		return "", fmt.Errorf("agent: signing key has no public key")
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", fmt.Errorf("agent: marshal signing key: %w", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), nil
}

// EncryptionPublicKey returns base64url(x25519 public key).
func (k *Keys) EncryptionPublicKey() (string, error) {
	if k == nil {
		return "", fmt.Errorf("agent: encryption key is not configured")
	}
	public, err := curve25519.X25519(k.Encryption[:], curve25519.Basepoint)
	if err != nil {
		return "", fmt.Errorf("agent: derive encryption public key: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(public), nil
}

// LoadOrCreateKeys reads or generates the agent's local key pair.
func LoadOrCreateKeys(stateDir string) (*Keys, error) {
	if stateDir == "" {
		return nil, fmt.Errorf("agent: state_dir is required")
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("agent: create state directory: %w", err)
	}
	signingPath := filepath.Join(stateDir, "signing.key")
	encryptionPath := filepath.Join(stateDir, "encryption.key")
	keys := &Keys{}
	// #nosec G304 -- path is an operator-configured or server-managed location
	raw, err := os.ReadFile(signingPath)
	switch {
	case err == nil:
		block, _ := pem.Decode(raw)
		if block == nil {
			return nil, fmt.Errorf("agent: signing.key is not PEM")
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("agent: parse signing.key: %w", err)
		}
		key, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("agent: signing.key is not Ed25519")
		}
		keys.Signing = key
	case os.IsNotExist(err):
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("agent: generate signing key: %w", err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			return nil, fmt.Errorf("agent: marshal signing key: %w", err)
		}
		if err := writeKeyFile(signingPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
			return nil, err
		}
		keys.Signing = private
	default:
		return nil, fmt.Errorf("agent: read signing.key: %w", err)
	}
	// #nosec G304 -- path is an operator-configured or server-managed location
	raw, err = os.ReadFile(encryptionPath)
	switch {
	case err == nil:
		if len(raw) != len(keys.Encryption) {
			return nil, fmt.Errorf("agent: encryption.key must be %d bytes", len(keys.Encryption))
		}
		copy(keys.Encryption[:], raw)
	case os.IsNotExist(err):
		if _, err := rand.Read(keys.Encryption[:]); err != nil {
			return nil, fmt.Errorf("agent: generate encryption key: %w", err)
		}
		if err := writeKeyFile(encryptionPath, keys.Encryption[:]); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("agent: read encryption.key: %w", err)
	}
	return keys, nil
}

func writeKeyFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".key-*")
	if err != nil {
		return fmt.Errorf("agent: create key temp file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agent: chmod key: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agent: write key: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("agent: sync key: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("agent: close key: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("agent: install key: %w", err)
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	if err := platform.SyncDir(dir); err != nil {
		return fmt.Errorf("agent: %w", err)
	}
	return nil
}
