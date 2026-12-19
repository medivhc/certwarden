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
	"time"

	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/platform"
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

// SigningKeySummary is the credential-free view of one token signing key on
// disk. Private key bytes are never returned by ListSigningKeys.
type SigningKeySummary struct {
	KID     string
	Path    string
	ModTime time.Time
	Active  bool
}

// ListSigningKeys validates and lists <dir>/*.key in activation order. The
// newest key (by modification time, then kid for deterministic ties) is the
// active signing key, matching LoadOrCreateKeyring. A missing directory is an
// empty keyring rather than an error so `keys list` is safe before first boot.
func ListSigningKeys(dir string) ([]SigningKeySummary, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("auth: signing key directory is required")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []SigningKeySummary{}, nil
		}
		return nil, fmt.Errorf("auth: read signing key directory: %w", err)
	}
	out := make([]SigningKeySummary, 0, len(entries))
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
		out = append(out, SigningKeySummary{KID: key.KID, Path: path, ModTime: info.ModTime().UTC()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ModTime.Equal(out[j].ModTime) {
			return out[i].KID < out[j].KID
		}
		return out[i].ModTime.Before(out[j].ModTime)
	})
	if len(out) > 0 {
		out[len(out)-1].Active = true
	}
	return out, nil
}

// RotateSigningKey generates a new Ed25519 token signing key, writes it as
// <dir>/<kid>.key with 0600 permissions using an atomic rename, and leaves all
// existing keys in place so tokens signed by the previous key still verify.
// The new key becomes active on the next serve start; the returned path is the
// file that was written.
func RotateSigningKey(dir string) (*cryptox.SigningKey, string, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, "", fmt.Errorf("auth: signing key directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", fmt.Errorf("auth: create signing key directory: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, "", fmt.Errorf("auth: read signing key directory: %w", err)
	}
	var latest time.Time
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".key") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, "", fmt.Errorf("auth: stat %s: %w", entry.Name(), err)
		}
		if info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}
	var key *cryptox.SigningKey
	var path string
	for attempt := 0; attempt < 3; attempt++ {
		generated, err := cryptox.GenerateSigningKey()
		if err != nil {
			return nil, "", err
		}
		candidate := filepath.Join(dir, generated.KID+".key")
		if _, err := os.Stat(candidate); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return nil, "", fmt.Errorf("auth: check signing key path: %w", err)
		}
		key = generated
		path = candidate
		break
	}
	if key == nil {
		return nil, "", fmt.Errorf("auth: could not allocate a unique signing key id")
	}
	data, err := cryptox.MarshalSigningKey(key)
	if err != nil {
		return nil, "", err
	}
	tmp, err := os.CreateTemp(dir, ".rotate-*.tmp")
	if err != nil {
		return nil, "", fmt.Errorf("auth: create temporary signing key: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return nil, "", fmt.Errorf("auth: chmod temporary signing key: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return nil, "", fmt.Errorf("auth: write signing key: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, "", fmt.Errorf("auth: sync signing key: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, "", fmt.Errorf("auth: close signing key: %w", err)
	}
	activeAt := time.Now().UTC()
	if !latest.IsZero() && !activeAt.After(latest) {
		activeAt = latest.Add(time.Second)
	}
	if err := os.Chtimes(tmpName, activeAt, activeAt); err != nil {
		return nil, "", fmt.Errorf("auth: timestamp signing key: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return nil, "", fmt.Errorf("auth: activate signing key: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return nil, "", err
	}
	return key, path, nil
}

func syncDir(dir string) error {
	if err := platform.SyncDir(dir); err != nil {
		return fmt.Errorf("auth: signing key directory: %w", err)
	}
	return nil
}
