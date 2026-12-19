package auth

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListSigningKeysMissingDirectoryIsEmpty(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "token-signing")
	keys, err := ListSigningKeys(dir)
	if err != nil {
		t.Fatalf("ListSigningKeys: %v", err)
	}
	if len(keys) != 0 {
		t.Fatalf("keys = %+v, want empty", keys)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("ListSigningKeys created the directory: %v", err)
	}
}

func TestListSigningKeysRequiresDir(t *testing.T) {
	if _, err := ListSigningKeys("  "); err == nil {
		t.Fatal("ListSigningKeys(empty) returned nil")
	}
	if _, _, err := RotateSigningKey(""); err == nil {
		t.Fatal("RotateSigningKey(empty) returned nil")
	}
}

func TestRotateSigningKeyKeepsOldKeysAndActivatesNew(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "token-signing")
	first, err := LoadOrCreateKeyring(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateKeyring: %v", err)
	}
	firstKID := first.ActiveKID()

	key, path, err := RotateSigningKey(dir)
	if err != nil {
		t.Fatalf("RotateSigningKey: %v", err)
	}
	if key == nil || key.KID == "" {
		t.Fatalf("rotated key = %+v", key)
	}
	if path != filepath.Join(dir, key.KID+".key") {
		t.Fatalf("rotated path = %q", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat rotated key: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("rotated key permissions = %o, want 600", perm)
	}

	keys, err := ListSigningKeys(dir)
	if err != nil {
		t.Fatalf("ListSigningKeys: %v", err)
	}
	if len(keys) != 2 {
		t.Fatalf("keys = %+v, want 2", keys)
	}
	if keys[len(keys)-1].KID != key.KID || !keys[len(keys)-1].Active {
		t.Fatalf("newest key is not active: %+v", keys)
	}
	if keys[0].KID != firstKID || keys[0].Active {
		t.Fatalf("old key state = %+v", keys[0])
	}

	reloaded, err := LoadOrCreateKeyring(dir)
	if err != nil {
		t.Fatalf("reload keyring: %v", err)
	}
	if reloaded.ActiveKID() != key.KID {
		t.Fatalf("active kid = %q, want %q", reloaded.ActiveKID(), key.KID)
	}
	activeKID, _, err := reloaded.ActiveSigningKey(context.Background())
	if err != nil || activeKID != key.KID {
		t.Fatalf("ActiveSigningKey = %q, %v", activeKID, err)
	}
	if _, err := reloaded.VerificationKey(context.Background(), firstKID); err != nil {
		t.Fatalf("old key should remain verifiable: %v", err)
	}
}

func TestRotateSigningKeyAvoidsSameTimestampTie(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "token-signing")
	first, err := LoadOrCreateKeyring(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateKeyring: %v", err)
	}
	firstPath := filepath.Join(dir, first.ActiveKID()+".key")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(firstPath, future, future); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	key, _, err := RotateSigningKey(dir)
	if err != nil {
		t.Fatalf("RotateSigningKey: %v", err)
	}
	keys, err := ListSigningKeys(dir)
	if err != nil {
		t.Fatalf("ListSigningKeys: %v", err)
	}
	if len(keys) != 2 || keys[len(keys)-1].KID != key.KID || !keys[len(keys)-1].Active {
		t.Fatalf("new key did not sort after future-dated key: %+v", keys)
	}
}
