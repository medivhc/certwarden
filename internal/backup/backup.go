// Package backup creates consistent, encrypted-at-rest backups of the
// certwarden data directory. The master key is intentionally excluded.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/tracing"
)

// Format identifies the backup manifest schema.
const Format = "certwarden.backup/v1"

// Manifest describes the contents of one backup archive.
type Manifest struct {
	Format        string    `json:"format"`
	CreatedAt     time.Time `json:"created_at"`
	SchemaVersion int       `json:"schema_version"`
	// DataDir is the absolute source directory. Restore uses it to rewrite
	// absolute certificate paths when the target directory differs.
	DataDir string            `json:"data_dir,omitempty"`
	Files   map[string]string `json:"files"`
}

// Snapshotter produces a consistent database snapshot at dest.
type Snapshotter interface {
	Snapshot(ctx context.Context, dest string) error
}

// Create writes a gzip-compressed tar archive containing a consistent database
// snapshot, certificate/account/signing-key files, and a checksum manifest. The
// master key, live database, and staging directory are never included.
func Create(ctx context.Context, st Snapshotter, dataDir, outPath string) (_ *Manifest, err error) {
	ctx, _ = tracing.Start(ctx, "backup.create")
	started := time.Now()
	tracing.Emit(ctx, tracing.LevelInfo, "backup.create.start",
		tracing.Str("data_dir", dataDir),
		tracing.Str("out", filepath.Base(outPath)),
	)
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "backup.create.error", err)
		}
		tracing.End(ctx)
	}()
	if st == nil {
		return nil, errors.New("backup: snapshotter is required")
	}
	if dataDir == "" {
		return nil, errors.New("backup: data directory is required")
	}
	if outPath == "" {
		return nil, errors.New("backup: output path is required")
	}
	parent := filepath.Dir(outPath)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, fmt.Errorf("backup: create output directory: %w", err)
	}
	tmpDir, err := os.MkdirTemp(parent, ".certwarden-backup-*")
	if err != nil {
		return nil, fmt.Errorf("backup: create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	snapshotPath := filepath.Join(tmpDir, "snapshot.db")
	snapshotStart := time.Now()
	tracing.Emit(ctx, tracing.LevelInfo, "backup.snapshot.start")
	if err := st.Snapshot(ctx, snapshotPath); err != nil {
		tracing.EmitError(ctx, "backup.snapshot.error", err, tracing.Dur("dur", time.Since(snapshotStart)))
		return nil, fmt.Errorf("backup: snapshot database: %w", err)
	}
	tracing.Emit(ctx, tracing.LevelInfo, "backup.snapshot.done", tracing.Dur("dur", time.Since(snapshotStart)))

	entries := []archiveEntry{{name: "snapshot.db", path: snapshotPath}}
	for _, sub := range []string{"certs", "acme", "token-signing"} {
		root := filepath.Join(dataDir, sub)
		if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("backup: stat %s: %w", root, err)
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(dataDir, path)
			if err != nil {
				return err
			}
			entries = append(entries, archiveEntry{name: filepath.ToSlash(rel), path: path, mode: info.Mode().Perm()})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("backup: collect %s: %w", root, err)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })

	absDataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("backup: resolve data directory: %w", err)
	}
	manifest := &Manifest{
		Format:        Format,
		CreatedAt:     time.Now().UTC(),
		SchemaVersion: 1,
		DataDir:       absDataDir,
		Files:         make(map[string]string, len(entries)),
	}
	for _, entry := range entries {
		sum, err := fileSHA256(entry.path)
		if err != nil {
			return nil, err
		}
		manifest.Files[entry.name] = sum
	}
	manifestPath := filepath.Join(tmpDir, "manifest.json")
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("backup: marshal manifest: %w", err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		return nil, fmt.Errorf("backup: write manifest: %w", err)
	}
	entries = append(entries, archiveEntry{name: "manifest.json", path: manifestPath, mode: 0o600})

	if err := writeArchive(parent, outPath, entries); err != nil {
		return nil, err
	}
	tracing.Emit(ctx, tracing.LevelInfo, "backup.create.done",
		tracing.Int("files", int64(len(manifest.Files))),
		tracing.Int("entries", int64(len(entries))),
		tracing.Dur("dur", time.Since(started)),
	)
	return manifest, nil
}

type archiveEntry struct {
	name string
	path string
	mode fs.FileMode
}

func fileSHA256(path string) (string, error) {
	// #nosec G304 -- path is an operator-configured or server-managed location
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("backup: open %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("backup: hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeArchive(parent, outPath string, entries []archiveEntry) error {
	tmp, err := os.CreateTemp(parent, ".certwarden-backup-out-*")
	if err != nil {
		return fmt.Errorf("backup: create output: %w", err)
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("backup: chmod output: %w", err)
	}
	gz := gzip.NewWriter(tmp)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		info, err := os.Stat(entry.path)
		if err != nil {
			return fmt.Errorf("backup: stat %s: %w", entry.name, err)
		}
		mode := entry.mode
		if mode == 0 {
			mode = info.Mode().Perm()
		}
		hdr := &tar.Header{
			Name:     strings.TrimPrefix(entry.name, "/"),
			Mode:     int64(mode),
			Size:     info.Size(),
			Typeflag: tar.TypeReg,
			ModTime:  info.ModTime().UTC(),
			Format:   tar.FormatPAX,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return fmt.Errorf("backup: write header %s: %w", entry.name, err)
		}
		f, err := os.Open(entry.path)
		if err != nil {
			return fmt.Errorf("backup: open %s: %w", entry.name, err)
		}
		if _, err := io.Copy(tw, f); err != nil {
			_ = f.Close()
			return fmt.Errorf("backup: archive %s: %w", entry.name, err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("backup: close %s: %w", entry.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("backup: close tar: %w", err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("backup: close gzip: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("backup: sync output: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("backup: close output: %w", err)
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		return fmt.Errorf("backup: publish output: %w", err)
	}
	ok = true
	return nil
}
