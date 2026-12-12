package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"medivhc/tracekit"

	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
)

func setupDataDir(t *testing.T) (*store.SQLiteStore, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	files := map[string]string{
		"certs/cert_0123456789abcdefghij/1/cert.pem":        "leaf",
		"certs/cert_0123456789abcdefghij/1/privkey.pem.enc": "CW1.v1.nonce.ciphertext",
		"certs/cert_0123456789abcdefghij/1/meta.json":       `{"serial":"01"}`,
		"acme/letsencrypt/acct_1/key.pem.enc":               "account-key",
		"token-signing/kid_abc.key":                         "signing-key",
		"tmp/staging/should-not-be-included":                "junk",
		"master.key":                                        "do-not-backup",
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return st, dir
}

func TestCreateBackupIncludesEncryptedStateButNotMasterKey(t *testing.T) {
	st, dataDir := setupDataDir(t)
	out := filepath.Join(t.TempDir(), "certwarden-backup.tar.gz")
	manifest, err := Create(context.Background(), st, dataDir, out)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if manifest.Format != Format {
		t.Fatalf("format = %q, want %q", manifest.Format, Format)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode = %o, want 600", info.Mode().Perm())
	}

	entries := readTarGz(t, out)
	for _, want := range []string{
		"snapshot.db",
		"manifest.json",
		"certs/cert_0123456789abcdefghij/1/cert.pem",
		"certs/cert_0123456789abcdefghij/1/privkey.pem.enc",
		"acme/letsencrypt/acct_1/key.pem.enc",
		"token-signing/kid_abc.key",
	} {
		if _, ok := entries[want]; !ok {
			t.Fatalf("backup missing %s; entries=%v", want, keys(entries))
		}
	}
	for _, banned := range []string{"master.key", "certwarden.db", "tmp/staging/should-not-be-included"} {
		if _, ok := entries[banned]; ok {
			t.Fatalf("backup must not contain %s", banned)
		}
	}
	if manifest.SchemaVersion != 1 {
		t.Fatalf("schema version = %d, want 1", manifest.SchemaVersion)
	}
	if len(manifest.Files) == 0 {
		t.Fatal("manifest has no file checksums")
	}
	for name, sum := range manifest.Files {
		body, ok := entries[name]
		if !ok {
			t.Fatalf("manifest references missing entry %s", name)
		}
		got := sha256.Sum256(body)
		if hex.EncodeToString(got[:]) != sum {
			t.Fatalf("checksum mismatch for %s", name)
		}
	}

	// Snapshot must be a usable SQLite database.
	snapPath := filepath.Join(t.TempDir(), "snapshot.db")
	if err := os.WriteFile(snapPath, entries["snapshot.db"], 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	db, err := sql.Open("sqlite", snapPath)
	if err != nil {
		t.Fatalf("open snapshot: %v", err)
	}
	defer db.Close()
	var version int
	if err := db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatalf("query snapshot schema: %v", err)
	}
	if version != 1 {
		t.Fatalf("snapshot schema version = %d, want 1", version)
	}
}

func TestCreateEmitsTraceEvents(t *testing.T) {
	st, dataDir := setupDataDir(t)
	traceDir := t.TempDir()
	rt, err := tracing.Init(tracing.Config{Dir: traceDir, FlushInterval: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("tracing.Init: %v", err)
	}
	defer rt.Close()

	out := filepath.Join(t.TempDir(), "backup.tar.gz")
	if _, err := Create(context.Background(), st, dataDir, out); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	events, err := tracekit.Query(tracekit.QueryFilter{Dir: traceDir, Event: "backup.*"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	var start, done bool
	for _, event := range events {
		if event.TraceID == 0 {
			t.Fatalf("event %s has no trace id", event.Name)
		}
		switch event.Name {
		case "backup.create.start":
			start = true
		case "backup.create.done":
			done = true
			if event.KV["files"] == nil {
				t.Fatalf("done event has no file count: %#v", event.KV)
			}
		}
	}
	if !start || !done {
		t.Fatalf("missing backup.create events: %+v", events)
	}
}

func TestCreateBackupMinimalDataDir(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	out := filepath.Join(t.TempDir(), "backup.tar.gz")
	manifest, err := Create(context.Background(), st, dir, out)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	entries := readTarGz(t, out)
	if _, ok := entries["snapshot.db"]; !ok {
		t.Fatal("missing snapshot.db")
	}
	if _, ok := entries["manifest.json"]; !ok {
		t.Fatal("missing manifest.json")
	}
	if manifest.CreatedAt.IsZero() {
		t.Fatal("manifest created_at is zero")
	}
}

func readTarGz(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open tar: %v", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("read %s: %v", hdr.Name, err)
		}
		out[hdr.Name] = body
	}
	return out
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestManifestJSONRoundTrip(t *testing.T) {
	m := Manifest{Format: Format, SchemaVersion: 1, Files: map[string]string{"a": strings.Repeat("0", 64)}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back Manifest
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.Files["a"] != m.Files["a"] {
		t.Fatal("manifest roundtrip mismatch")
	}
}
