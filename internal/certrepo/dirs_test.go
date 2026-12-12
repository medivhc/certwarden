package certrepo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureDirCreatesMissingParentsAndReportsReuse(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "certs", "cert_example")

	created, err := ensureDir(path)
	if err != nil {
		t.Fatalf("ensureDir: %v", err)
	}
	if !created {
		t.Fatal("ensureDir did not report creating the directory")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat created directory: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("%s is not a directory", path)
	}

	created, err = ensureDir(path)
	if err != nil {
		t.Fatalf("ensureDir existing: %v", err)
	}
	if created {
		t.Fatal("ensureDir reported creating an existing directory")
	}
}
