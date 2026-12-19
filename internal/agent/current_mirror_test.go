//go:build !windows

package agent

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMirrorCurrentDirReplacesExistingDirectory exercises the Windows copy and
// swap fallback on Unix so the shared algorithm is covered by the normal test
// run as well as cross-compilation.
func TestMirrorCurrentDirReplacesExistingDirectory(t *testing.T) {
	root := t.TempDir()
	versionDir := filepath.Join(root, "1")
	currentDir := filepath.Join(root, "current")
	if err := os.MkdirAll(versionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(versionDir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "cert.pem"), []byte("new-cert"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "key.pem"), []byte("new-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(currentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(currentDir, "stale.pem"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(currentDir+".tmp", []byte("leftover"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := mirrorCurrentDir(versionDir, currentDir); err != nil {
		t.Fatalf("mirrorCurrentDir: %v", err)
	}

	assertFileContent(t, filepath.Join(currentDir, "cert.pem"), "new-cert")
	assertFileContent(t, filepath.Join(currentDir, "key.pem"), "new-key")
	for _, gone := range []string{
		filepath.Join(currentDir, "stale.pem"),
		filepath.Join(currentDir, "nested"),
		currentDir + ".tmp",
	} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Errorf("%s still exists after mirror (err=%v)", gone, err)
		}
	}
	if info, err := os.Stat(filepath.Join(currentDir, "key.pem")); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm()&0o077 != 0 {
		t.Errorf("key.pem mode = %o, want owner-only", info.Mode().Perm())
	}
}

func TestMirrorCurrentDirFailurePreservesPreviousCurrent(t *testing.T) {
	root := t.TempDir()
	currentDir := filepath.Join(root, "current")
	if err := os.MkdirAll(currentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(currentDir, "cert.pem"), []byte("old-cert"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := mirrorCurrentDir(filepath.Join(root, "missing-version"), currentDir); err == nil {
		t.Fatal("mirrorCurrentDir with missing version succeeded")
	}
	assertFileContent(t, filepath.Join(currentDir, "cert.pem"), "old-cert")
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}
