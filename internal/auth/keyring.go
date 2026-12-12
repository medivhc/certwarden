package auth

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/medivhc/certwarden/internal/cryptox"
)

// FileKeyring loads every <kid>.key file in a directory and selects the most
// recently modified one as the active signing key. When the directory has no
// key, LoadOrCreateKeyring generates one with 0600 permissions.
type FileKeyring struct {
	mu        sync.RWMutex
	activeKID string
	keys      map[string]*cryptox.SigningKey
}

// NewKeyring builds an in-memory keyring. The first key is active.
func NewKeyring(keys ...*cryptox.SigningKey) (*FileKeyring, error) {
	if len(keys) == 0 {
		return nil, fmt.Errorf("auth: keyring requires at least one key")
	}
	kr := &FileKeyring{keys: make(map[string]*cryptox.SigningKey, len(keys))}
	for _, key := range keys {
		if key == nil || key.KID == "" || len(key.Private) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("auth: invalid signing key")
		}
		kr.keys[key.KID] = key
	}
	kr.activeKID = keys[0].KID
	return kr, nil
}

// LoadOrCreateKeyring loads <dir>/*.key, generating a key when the directory
// is empty. The active key is the newest file so rotation can be performed by
// dropping in a new key and restarting the server.
func LoadOrCreateKeyring(dir string) (*FileKeyring, error) {
	if dir == "" {
		return nil, fmt.Errorf("auth: signing key directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("auth: create signing key directory: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("auth: read signing key directory: %w", err)
	}
	type loaded struct {
		key   *cryptox.SigningKey
		mtime int64
	}
	var found []loaded
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".key") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		key, err := cryptox.LoadSigningKey(path)
		if err != nil {
			return nil, fmt.Errorf("auth: load %s: %w", path, err)
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("auth: stat %s: %w", path, err)
		}
		found = append(found, loaded{key: key, mtime: info.ModTime().UnixNano()})
	}
	if len(found) == 0 {
		key, err := cryptox.GenerateSigningKey()
		if err != nil {
			return nil, err
		}
		data, err := cryptox.MarshalSigningKey(key)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, key.KID+".key")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, fmt.Errorf("auth: write signing key: %w", err)
		}
		if err := syncDir(dir); err != nil {
			return nil, err
		}
		kr, err := NewKeyring(key)
		if err != nil {
			return nil, err
		}
		kr.activeKID = key.KID
		return kr, nil
	}
	sort.Slice(found, func(i, j int) bool { return found[i].mtime < found[j].mtime })
	keys := make([]*cryptox.SigningKey, 0, len(found))
	for _, item := range found {
		keys = append(keys, item.key)
	}
	kr, err := NewKeyring(keys...)
	if err != nil {
		return nil, err
	}
	kr.activeKID = found[len(found)-1].key.KID
	return kr, nil
}

// ActiveSigningKey implements SigningKeySource.
func (k *FileKeyring) ActiveSigningKey(context.Context) (string, ed25519.PrivateKey, error) {
	if k == nil {
		return "", nil, fmt.Errorf("auth: keyring is not configured")
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	key := k.keys[k.activeKID]
	if key == nil {
		return "", nil, fmt.Errorf("auth: no active signing key")
	}
	return key.KID, key.Private, nil
}

// VerificationKey implements SigningKeySource.
func (k *FileKeyring) VerificationKey(_ context.Context, kid string) (ed25519.PublicKey, error) {
	if k == nil {
		return nil, fmt.Errorf("auth: keyring is not configured")
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	key := k.keys[kid]
	if key == nil {
		return nil, fmt.Errorf("auth: unknown key id")
	}
	return key.Public, nil
}

// ActiveKID returns the key id used for new tokens.
func (k *FileKeyring) ActiveKID() string {
	if k == nil {
		return ""
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.activeKID
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("auth: open signing key directory: %w", err)
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return fmt.Errorf("auth: sync signing key directory: %w", err)
	}
	return nil
}
