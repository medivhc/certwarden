// Package recovery restores certwarden backups and proves that the restored
// certificate state is usable.
//
// A backup contains a consistent SQLite snapshot, certificate versions with
// their encrypted private keys, ACME account material, and token signing keys.
// The master key is intentionally excluded and must be supplied separately for
// a full drill.
package recovery

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/medivhc/certwarden/internal/backup"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

const (
	// SnapshotName is the database file name inside a backup archive.
	SnapshotName = "snapshot.db"
	// DatabaseName is the live database file name used by warden-server.
	DatabaseName = "certwarden.db"
	// ManifestName is the checksum manifest inside a backup archive.
	ManifestName = "manifest.json"
	// DefaultMaxBytes bounds the total uncompressed archive size.
	DefaultMaxBytes int64 = 2 << 30 // 2 GiB
)

// ExtractOptions controls safe extraction.
type ExtractOptions struct {
	// MaxBytes limits the total uncompressed size. Zero uses DefaultMaxBytes.
	MaxBytes int64
	// AllowNonEmpty permits extraction into a directory that already contains
	// files. It is used by Restore --force.
	AllowNonEmpty bool
}

// ExtractResult describes one extracted archive.
type ExtractResult struct {
	Dir          string           `json:"dir"`
	Backup       string           `json:"backup"`
	Manifest     *backup.Manifest `json:"manifest"`
	Files        int              `json:"files"`
	Bytes        int64            `json:"bytes"`
	DatabasePath string           `json:"database_path"`
	Warnings     []string         `json:"warnings,omitempty"`
}

// RestoreOptions controls a real restore into a target data directory.
type RestoreOptions struct {
	// Force permits overwriting an existing database and non-empty target.
	Force bool
	// MaxBytes limits the total uncompressed size. Zero uses DefaultMaxBytes.
	MaxBytes int64
	// SkipPathRewrite leaves absolute paths from the source data directory in
	// the restored database. It is rarely useful outside diagnostics.
	SkipPathRewrite bool
}

// Extract safely unpacks a backup archive into dest and verifies the manifest
// checksums. Absolute paths, parent traversal, links, devices, duplicate
// entries, and unexpected files are rejected.
func Extract(ctx context.Context, archivePath, dest string, opts ExtractOptions) (_ *ExtractResult, err error) {
	ctx, _ = tracing.Start(ctx, "recovery.extract")
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "recovery.extract.error", err, tracing.Str("archive", filepath.Base(archivePath)))
		}
		tracing.End(ctx)
	}()
	if archivePath == "" {
		return nil, errors.New("recovery: archive path is required")
	}
	if dest == "" {
		return nil, errors.New("recovery: destination directory is required")
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	dest, err = filepath.Abs(dest)
	if err != nil {
		return nil, fmt.Errorf("recovery: resolve destination: %w", err)
	}
	if info, statErr := os.Lstat(dest); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("recovery: destination %s is a symbolic link", dest)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("recovery: destination %s is not a directory", dest)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("recovery: stat destination: %w", statErr)
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return nil, fmt.Errorf("recovery: create destination: %w", err)
	}
	if !opts.AllowNonEmpty {
		entries, err := os.ReadDir(dest)
		if err != nil {
			return nil, fmt.Errorf("recovery: read destination: %w", err)
		}
		if len(entries) != 0 {
			return nil, fmt.Errorf("recovery: destination %s is not empty", dest)
		}
	}

	// #nosec G304 -- path is an operator-configured or server-managed location
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, fmt.Errorf("recovery: open archive: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("recovery: read gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	seen := make(map[string]struct{})
	extracted := make(map[string]struct{})
	var total int64
	var files int
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("recovery: read archive entry: %w", err)
		}
		name := filepath.ToSlash(filepath.Clean(hdr.Name))
		if name == "." || name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			return nil, fmt.Errorf("recovery: duplicate archive entry %q", name)
		}
		seen[name] = struct{}{}
		target, err := secureJoin(dest, name)
		if err != nil {
			return nil, err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := rejectSymlinkPath(dest, target); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(target, 0o700); err != nil {
				return nil, fmt.Errorf("recovery: create directory %s: %w", name, err)
			}
			continue
		case tar.TypeReg:
		default:
			return nil, fmt.Errorf("recovery: unsupported archive entry %q (type %d)", name, hdr.Typeflag)
		}
		if hdr.Size < 0 {
			return nil, fmt.Errorf("recovery: negative size for %q", name)
		}
		total += hdr.Size
		if total > opts.MaxBytes {
			return nil, fmt.Errorf("recovery: archive expands beyond %d bytes", opts.MaxBytes)
		}
		if err := rejectSymlinkPath(dest, filepath.Dir(target)); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return nil, fmt.Errorf("recovery: create parent for %s: %w", name, err)
		}
		if err := rejectSymlinkPath(dest, target); err != nil {
			return nil, err
		}
		// #nosec G304 -- path is an operator-configured or server-managed location
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, fmt.Errorf("recovery: create %s: %w", name, err)
		}
		written, copyErr := io.Copy(out, io.LimitReader(tr, hdr.Size))
		if copyErr == nil && written != hdr.Size {
			copyErr = fmt.Errorf("short entry: wrote %d of %d bytes", written, hdr.Size)
		}
		if syncErr := out.Sync(); copyErr == nil {
			copyErr = syncErr
		}
		closeErr := out.Close()
		if copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			return nil, fmt.Errorf("recovery: extract %s: %w", name, copyErr)
		}
		if err := os.Chmod(target, 0o600); err != nil {
			return nil, fmt.Errorf("recovery: chmod %s: %w", name, err)
		}
		extracted[name] = struct{}{}
		files++
	}

	manifest, err := readManifest(dest)
	if err != nil {
		return nil, err
	}
	if manifest.Format != backup.Format {
		return nil, fmt.Errorf("recovery: unexpected manifest format %q", manifest.Format)
	}
	if err := verifyExtracted(dest, manifest, extracted); err != nil {
		return nil, err
	}
	result := &ExtractResult{
		Dir:      dest,
		Backup:   archivePath,
		Manifest: manifest,
		Files:    files,
		Bytes:    total,
	}
	if _, err := os.Stat(filepath.Join(dest, SnapshotName)); err == nil {
		result.DatabasePath = filepath.Join(dest, SnapshotName)
	} else if _, err := os.Stat(filepath.Join(dest, DatabaseName)); err == nil {
		result.DatabasePath = filepath.Join(dest, DatabaseName)
	} else {
		return nil, fmt.Errorf("recovery: archive contains neither %s nor %s", SnapshotName, DatabaseName)
	}
	return result, nil
}

// Restore extracts a backup into dest, renames the snapshot to the live
// database name, and rewrites absolute paths when dest differs from the source
// data directory. Existing database files require Force.
func Restore(ctx context.Context, archivePath, dest string, opts RestoreOptions) (_ *ExtractResult, err error) {
	ctx, _ = tracing.Start(ctx, "recovery.restore")
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "recovery.restore.error", err, tracing.Str("archive", filepath.Base(archivePath)))
		}
		tracing.End(ctx)
	}()
	if dest == "" {
		return nil, errors.New("recovery: destination directory is required")
	}
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return nil, fmt.Errorf("recovery: resolve destination: %w", err)
	}
	if !opts.Force {
		for _, name := range []string{DatabaseName, SnapshotName} {
			if _, statErr := os.Stat(filepath.Join(absDest, name)); statErr == nil {
				return nil, fmt.Errorf("recovery: %s already exists in %s (use --force to overwrite)", name, absDest)
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return nil, fmt.Errorf("recovery: stat %s: %w", name, statErr)
			}
		}
	}
	// Force extracts over the existing tree. The old live database is moved
	// aside only after extraction and checksum verification succeed, so a
	// corrupt archive cannot destroy the last known-good database.
	result, err := Extract(ctx, archivePath, absDest, ExtractOptions{
		MaxBytes:      opts.MaxBytes,
		AllowNonEmpty: opts.Force,
	})
	if err != nil {
		return nil, err
	}
	snapshot := filepath.Join(absDest, SnapshotName)
	live := filepath.Join(absDest, DatabaseName)
	if result.DatabasePath == snapshot {
		if _, statErr := os.Stat(live); statErr == nil {
			backup := live + ".pre-restore-" + time.Now().UTC().Format("20060102T150405Z")
			if err := os.Rename(live, backup); err != nil {
				return nil, fmt.Errorf("recovery: preserve previous database: %w", err)
			}
			result.Warnings = append(result.Warnings, "previous database kept at "+backup)
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return nil, fmt.Errorf("recovery: stat previous database: %w", statErr)
		}
		if err := os.Rename(snapshot, live); err != nil {
			return nil, fmt.Errorf("recovery: activate database: %w", err)
		}
		result.DatabasePath = live
	} else if result.DatabasePath != live {
		return nil, fmt.Errorf("recovery: unexpected database path %s", result.DatabasePath)
	}

	if result.Manifest != nil && result.Manifest.DataDir != "" && !opts.SkipPathRewrite {
		oldRoot, err := filepath.Abs(result.Manifest.DataDir)
		if err != nil {
			return nil, fmt.Errorf("recovery: resolve source data directory: %w", err)
		}
		if oldRoot != absDest {
			if err := rewritePaths(ctx, live, oldRoot, absDest); err != nil {
				return nil, err
			}
		}
	} else if result.Manifest != nil && result.Manifest.DataDir == "" {
		result.Warnings = append(result.Warnings, "manifest has no source data directory; absolute paths were not rewritten")
	}
	tracing.Emit(ctx, tracing.LevelInfo, "recovery.restore.done",
		tracing.Str("dir", absDest),
		tracing.Int("files", int64(result.Files)),
		tracing.Int("bytes", result.Bytes),
	)
	return result, nil
}

func secureJoin(root, name string) (string, error) {
	name = filepath.FromSlash(name)
	if name == "" || filepath.IsAbs(name) {
		return "", fmt.Errorf("recovery: unsafe archive path %q", name)
	}
	clean := filepath.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("recovery: unsafe archive path %q", name)
	}
	target := filepath.Join(root, clean)
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("recovery: archive path %q escapes destination", name)
	}
	return target, nil
}

// rejectSymlinkPath refuses to traverse an existing symbolic link inside the
// destination. This blocks archive entries from writing through a pre-existing
// link when restoring into a non-empty directory with --force.
func rejectSymlinkPath(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("recovery: unsafe extraction target %s", target)
	}
	if rel == "." {
		return nil
	}
	current := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("recovery: inspect %s: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("recovery: refusing to write through symbolic link %s", current)
		}
	}
	return nil
}

func readManifest(dir string) (*backup.Manifest, error) {
	// #nosec G304 -- path is an operator-configured or server-managed location
	raw, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err != nil {
		return nil, fmt.Errorf("recovery: read manifest: %w", err)
	}
	var manifest backup.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("recovery: parse manifest: %w", err)
	}
	if manifest.SchemaVersion != 1 {
		return nil, fmt.Errorf("recovery: unsupported manifest schema %d", manifest.SchemaVersion)
	}
	return &manifest, nil
}

func verifyExtracted(dir string, manifest *backup.Manifest, extracted map[string]struct{}) error {
	if len(manifest.Files) == 0 {
		return errors.New("recovery: manifest has no files")
	}
	// Every file that appeared in the archive must be declared by the
	// manifest. Pre-existing files in the destination are allowed: an
	// in-place restore legitimately keeps master.key and other local state.
	for name := range extracted {
		if name == ManifestName {
			continue
		}
		if _, ok := manifest.Files[name]; !ok {
			return fmt.Errorf("recovery: unexpected archive entry %s", name)
		}
	}
	for name, want := range manifest.Files {
		target, err := secureJoin(dir, name)
		if err != nil {
			return err
		}
		sum, err := fileSHA256(target)
		if err != nil {
			return fmt.Errorf("recovery: verify %s: %w", name, err)
		}
		if sum != want {
			return fmt.Errorf("recovery: checksum mismatch for %s", name)
		}
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	// #nosec G304 -- path is an operator-configured or server-managed location
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func rewritePaths(ctx context.Context, dbPath, oldRoot, newRoot string) error {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return fmt.Errorf("recovery: open restored database: %w", err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("recovery: begin path rewrite: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	type column struct {
		table  string
		key    string
		column string
	}
	columns := []column{
		{table: "certificate_versions", key: "id", column: "cert_pem_path"},
		{table: "certificate_versions", key: "id", column: "chain_pem_path"},
		{table: "certificate_versions", key: "id", column: "fullchain_pem_path"},
		{table: "certificate_versions", key: "id", column: "privkey_enc_path"},
		{table: "acme_accounts", key: "id", column: "account_key_enc_path"},
	}
	for _, col := range columns {
		if err := rewriteColumn(ctx, tx, col.table, col.key, col.column, oldRoot, newRoot); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("recovery: commit path rewrite: %w", err)
	}
	return nil
}

func rewriteColumn(ctx context.Context, tx *sql.Tx, table, key, column, oldRoot, newRoot string) error {
	// #nosec G202 -- fragment is built from internal constants and values are bound
	rows, err := tx.QueryContext(ctx, `SELECT `+key+`, `+column+` FROM `+table)
	if err != nil {
		return fmt.Errorf("recovery: read %s.%s: %w", table, column, err)
	}
	type update struct {
		key   string
		value string
	}
	var updates []update
	for rows.Next() {
		var id, value string
		if err := rows.Scan(&id, &value); err != nil {
			_ = rows.Close()
			return fmt.Errorf("recovery: scan %s.%s: %w", table, column, err)
		}
		if rewritten, ok := replaceRoot(value, oldRoot, newRoot); ok {
			updates = append(updates, update{key: id, value: rewritten})
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("recovery: iterate %s.%s: %w", table, column, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("recovery: close %s.%s: %w", table, column, err)
	}
	for _, update := range updates {
		// #nosec G202 -- fragment is built from internal constants and values are bound
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET `+column+` = ? WHERE `+key+` = ?`, update.value, update.key); err != nil {
			return fmt.Errorf("recovery: rewrite %s.%s: %w", table, column, err)
		}
	}
	return nil
}

func replaceRoot(value, oldRoot, newRoot string) (string, bool) {
	if value == "" {
		return "", false
	}
	if value == oldRoot {
		return newRoot, true
	}
	prefix := oldRoot + string(filepath.Separator)
	if strings.HasPrefix(value, prefix) {
		return filepath.Join(newRoot, strings.TrimPrefix(value, prefix)), true
	}
	return "", false
}

// VerifyOptions controls restored-state verification.
type VerifyOptions struct {
	// MasterKey is required to decrypt certificate private keys. When nil,
	// AllowMissingMasterKey must be set to downgrade the check to a warning.
	MasterKey *cryptox.MasterKey
	// AllowMissingMasterKey permits a partial drill without private keys.
	AllowMissingMasterKey bool
	// AllowExpired records expired or not-yet-valid certificates as warnings
	// instead of failures.
	AllowExpired bool
	// Now is injectable for deterministic tests.
	Now func() time.Time
}

// CertificateResult is the per-certificate drill outcome.
type CertificateResult struct {
	ID                string    `json:"id"`
	PrimaryDomain     string    `json:"primary_domain"`
	Version           int       `json:"version"`
	FingerprintSHA256 string    `json:"fingerprint_sha256,omitempty"`
	NotAfter          time.Time `json:"not_after"`
	DaysLeft          int       `json:"days_left"`
	Status            string    `json:"status"`
	Errors            []string  `json:"errors,omitempty"`
	Warnings          []string  `json:"warnings,omitempty"`
}

func (r *CertificateResult) fail(format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf(format, args...))
	r.Status = "failed"
}

func (r *CertificateResult) warn(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
	if r.Status == "ok" {
		r.Status = "warning"
	}
}

// VerifyReport is the machine-readable recovery drill result.
type VerifyReport struct {
	OK            bool                `json:"ok"`
	Dir           string              `json:"dir"`
	DatabasePath  string              `json:"database_path"`
	SchemaVersion int                 `json:"schema_version"`
	Certificates  []CertificateResult `json:"certificates"`
	SigningKeys   int                 `json:"signing_keys"`
	Warnings      []string            `json:"warnings,omitempty"`
	Errors        []string            `json:"errors,omitempty"`
}

func (r *VerifyReport) fail(format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf(format, args...))
	r.OK = false
}

func (r *VerifyReport) warn(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

// Verify opens the restored database, checks its integrity, and proves that
// every current certificate version is complete, decryptable, matches its
// database metadata, and is currently valid.
func Verify(ctx context.Context, dir string, opts VerifyOptions) (_ *VerifyReport, err error) {
	ctx, _ = tracing.Start(ctx, "recovery.verify")
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "recovery.verify.error", err, tracing.Str("dir", dir))
		}
		tracing.End(ctx)
	}()
	if dir == "" {
		return nil, errors.New("recovery: data directory is required")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("recovery: resolve data directory: %w", err)
	}
	report := &VerifyReport{Dir: absDir, OK: true}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	dbPath := filepath.Join(absDir, DatabaseName)
	if _, statErr := os.Stat(dbPath); errors.Is(statErr, os.ErrNotExist) {
		dbPath = filepath.Join(absDir, SnapshotName)
	}
	if _, statErr := os.Stat(dbPath); statErr != nil {
		report.fail("database not found in %s", absDir)
		return report, fmt.Errorf("recovery: database not found in %s", absDir)
	}
	report.DatabasePath = dbPath

	st, err := store.Open(dbPath)
	if err != nil {
		report.fail("open database: %v", err)
		return report, err
	}
	defer st.Close()
	if err := st.IntegrityCheck(ctx); err != nil {
		report.fail("database integrity: %v", err)
		return report, nil
	}
	version, err := st.SchemaVersion(ctx)
	if err != nil {
		report.fail("database schema: %v", err)
		return report, nil
	}
	report.SchemaVersion = version
	if version < 1 {
		report.fail("database schema version is %d", version)
		return report, nil
	}

	certs, err := st.ListCertificates(ctx)
	if err != nil {
		report.fail("list certificates: %v", err)
		return report, nil
	}
	if len(certs) == 0 {
		report.warn("restored database contains no certificates")
	}
	for _, cert := range certs {
		result := checkCertificate(ctx, st, absDir, cert, opts, now)
		report.Certificates = append(report.Certificates, *result)
		for _, problem := range result.Errors {
			report.fail("certificate %s: %s", cert.ID, problem)
		}
		for _, warning := range result.Warnings {
			report.warn("certificate %s: %s", cert.ID, warning)
		}
	}

	signingDir := filepath.Join(absDir, "token-signing")
	entries, err := os.ReadDir(signingDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			report.warn("token-signing directory is missing")
		} else {
			report.fail("read token-signing directory: %v", err)
		}
	} else {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".key") {
				continue
			}
			if _, err := cryptox.LoadSigningKey(filepath.Join(signingDir, entry.Name())); err != nil {
				report.fail("signing key %s: %v", entry.Name(), err)
				continue
			}
			report.SigningKeys++
		}
		if report.SigningKeys == 0 {
			report.warn("token-signing directory contains no keys")
		}
	}

	if opts.MasterKey == nil && !opts.AllowMissingMasterKey {
		report.fail("master key is required for a full drill")
	}
	tracing.Emit(ctx, tracing.LevelInfo, "recovery.verify.done",
		tracing.Str("dir", absDir),
		tracing.Bool("ok", report.OK),
		tracing.Int("certificates", int64(len(report.Certificates))),
	)
	return report, nil
}

func checkCertificate(ctx context.Context, st store.Store, dataDir string, cert *modelCertificate, opts VerifyOptions, now time.Time) *CertificateResult {
	result := &CertificateResult{
		ID:            cert.ID,
		PrimaryDomain: cert.PrimaryDomain,
		NotAfter:      cert.NotAfter.UTC(),
		DaysLeft:      int(cert.NotAfter.Sub(now).Hours() / 24),
		Status:        "ok",
	}
	version, err := st.GetCurrentVersion(ctx, cert.ID)
	if err != nil {
		result.fail("load current version: %v", err)
		return result
	}
	result.Version = version.Version
	result.FingerprintSHA256 = version.FingerprintSHA256
	versionDir := filepath.Join(dataDir, "certs", cert.ID, strconv.Itoa(version.Version))
	certPath := dataFile(dataDir, version.CertPEMPath, filepath.Join(versionDir, "cert.pem"))
	chainPath := dataFile(dataDir, version.ChainPEMPath, filepath.Join(versionDir, "chain.pem"))
	fullchainPath := dataFile(dataDir, version.FullchainPEMPath, filepath.Join(versionDir, "fullchain.pem"))
	keyPath := dataFile(dataDir, version.PrivKeyEncPath, filepath.Join(versionDir, "privkey.pem.enc"))

	// #nosec G304 -- path is an operator-configured or server-managed location
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		result.fail("read certificate: %v", err)
		return result
	}
	leafCerts, err := parseCertificates(certPEM)
	if err != nil {
		result.fail("parse certificate: %v", err)
		return result
	}
	leaf := leafCerts[0]
	if got, want := fingerprintHex(leaf), version.FingerprintSHA256; got != want {
		result.fail("fingerprint %s does not match database %s", got, want)
	}
	if got, want := fingerprintHex(leaf), cert.FingerprintSHA256; got != want {
		result.fail("certificate fingerprint %s does not match logical certificate %s", got, want)
	}
	if got, want := serialString(leaf), version.Serial; got != want {
		result.fail("serial %s does not match database %s", got, want)
	}
	if !version.NotBefore.IsZero() && !version.NotBefore.Equal(leaf.NotBefore) {
		result.fail("not_before %s does not match database %s",
			leaf.NotBefore.UTC().Format(time.RFC3339), version.NotBefore.UTC().Format(time.RFC3339))
	}
	if !version.NotAfter.IsZero() && !version.NotAfter.Equal(leaf.NotAfter) {
		result.fail("not_after %s does not match database %s",
			leaf.NotAfter.UTC().Format(time.RFC3339), version.NotAfter.UTC().Format(time.RFC3339))
	}
	if !cert.NotAfter.IsZero() && !cert.NotAfter.Equal(leaf.NotAfter) {
		result.fail("logical certificate not_after %s does not match leaf %s",
			cert.NotAfter.UTC().Format(time.RFC3339), leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	names, err := st.ListCertificateNames(ctx, cert.ID)
	if err != nil {
		result.fail("load certificate names: %v", err)
	} else if err := matchNames(leaf, names); err != nil {
		result.fail("%v", err)
	}
	if err := validateKeyType(cert.KeyType, leaf); err != nil {
		result.fail("%v", err)
	}
	if now.Before(leaf.NotBefore) {
		if opts.AllowExpired {
			result.warn("certificate is not valid before %s", leaf.NotBefore.UTC().Format(time.RFC3339))
		} else {
			result.fail("certificate is not valid before %s", leaf.NotBefore.UTC().Format(time.RFC3339))
		}
	}
	if now.After(leaf.NotAfter) {
		if opts.AllowExpired {
			result.warn("certificate expired at %s", leaf.NotAfter.UTC().Format(time.RFC3339))
		} else {
			result.fail("certificate expired at %s", leaf.NotAfter.UTC().Format(time.RFC3339))
		}
	}

	if opts.MasterKey == nil {
		if opts.AllowMissingMasterKey {
			result.warn("private key check skipped: master key not supplied")
		}
	} else {
		// #nosec G304 -- path is an operator-configured or server-managed location
		envelope, err := os.ReadFile(keyPath)
		if err != nil {
			result.fail("read encrypted private key: %v", err)
		} else {
			keyPEM, err := opts.MasterKey.Decrypt(cert.ID, version.Version, envelope)
			if err != nil {
				result.fail("decrypt private key: %v", err)
			} else {
				if err := matchPrivateKeyPEM(keyPEM, leaf); err != nil {
					result.fail("%v", err)
				}
				for i := range keyPEM {
					keyPEM[i] = 0
				}
			}
		}
	}

	// #nosec G304 -- path is an operator-configured or server-managed location
	fullchainPEM, err := os.ReadFile(fullchainPath)
	if err != nil {
		result.fail("read fullchain: %v", err)
	} else {
		chain, err := parseCertificates(fullchainPEM)
		if err != nil {
			result.fail("parse fullchain: %v", err)
		} else if err := verifyChain(leaf, chain); err != nil {
			result.fail("%v", err)
		}
		// #nosec G304 -- path is an operator-configured or server-managed location
		chainPEM, err := os.ReadFile(chainPath)
		if err != nil {
			result.fail("read chain: %v", err)
		} else if len(bytes.TrimSpace(chainPEM)) == 0 {
			if len(chain) != 1 {
				result.fail("chain is empty but fullchain has %d certificates", len(chain))
			}
		} else if chainCerts, err := parseCertificates(chainPEM); err != nil {
			result.fail("parse chain: %v", err)
		} else if err := sameCertificates(chainCerts, chain[1:]); err != nil {
			result.fail("%v", err)
		}
	}
	return result
}

// modelCertificate is the subset of model.Certificate used by the drill.
// Keeping it local makes the recovery package's dependency surface explicit.
type modelCertificate = model.Certificate

func dataFile(dataDir, stored, fallback string) string {
	if stored != "" {
		if abs, err := filepath.Abs(stored); err == nil && within(dataDir, abs) {
			if _, err := os.Stat(abs); err == nil {
				return abs
			}
		}
	}
	return fallback
}

func within(root, path string) bool {
	root, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func parseCertificates(raw []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	rest := raw
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = remaining
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, errors.New("no certificates found")
	}
	return certs, nil
}

func fingerprintHex(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

func serialString(cert *x509.Certificate) string {
	raw := cert.SerialNumber.Bytes()
	if len(raw) == 0 {
		return "00"
	}
	parts := make([]string, len(raw))
	for i, b := range raw {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func matchNames(leaf *x509.Certificate, requested []string) error {
	want := append([]string(nil), requested...)
	got := append([]string(nil), leaf.DNSNames...)
	for i := range want {
		want[i] = normalizeName(want[i])
	}
	for i := range got {
		got[i] = normalizeName(got[i])
	}
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(want, "\x00") != strings.Join(got, "\x00") {
		return fmt.Errorf("SAN mismatch: database %v, certificate %v", requested, leaf.DNSNames)
	}
	return nil
}

func normalizeName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

func validateKeyType(keyType protocolKeyType, leaf *x509.Certificate) error {
	switch string(keyType) {
	case "ecdsa-p256":
		key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
		if !ok || key.Curve != elliptic.P256() {
			return errors.New("certificate public key is not ECDSA P-256")
		}
	case "rsa-2048", "rsa-4096":
		key, ok := leaf.PublicKey.(*rsa.PublicKey)
		if !ok {
			return errors.New("certificate public key is not RSA")
		}
		want := 2048
		if string(keyType) == "rsa-4096" {
			want = 4096
		}
		if key.N.BitLen() != want {
			return fmt.Errorf("certificate RSA key is %d bits, want %d", key.N.BitLen(), want)
		}
	default:
		return fmt.Errorf("unknown key type %q", keyType)
	}
	return nil
}

type protocolKeyType = protocol.KeyType

func matchPrivateKeyPEM(keyPEM []byte, leaf *x509.Certificate) error {
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return errors.New("private key is not PEM")
	}
	var key crypto.PrivateKey
	var err error
	if key, err = x509.ParsePKCS8PrivateKey(block.Bytes); err != nil {
		if key, err = x509.ParseECPrivateKey(block.Bytes); err != nil {
			if key, err = x509.ParsePKCS1PrivateKey(block.Bytes); err != nil {
				return errors.New("unsupported private key encoding")
			}
		}
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return errors.New("private key does not implement crypto.Signer")
	}
	keyDER, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return fmt.Errorf("marshal private key public half: %w", err)
	}
	certDER, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil {
		return fmt.Errorf("marshal certificate public key: %w", err)
	}
	if !bytes.Equal(keyDER, certDER) {
		return errors.New("private key does not match leaf certificate")
	}
	return nil
}

func verifyChain(leaf *x509.Certificate, chain []*x509.Certificate) error {
	if len(chain) == 0 {
		return errors.New("fullchain is empty")
	}
	if !bytes.Equal(chain[0].Raw, leaf.Raw) {
		return errors.New("fullchain does not start with the leaf certificate")
	}
	for i := 0; i+1 < len(chain); i++ {
		if err := chain[i].CheckSignatureFrom(chain[i+1]); err != nil {
			return fmt.Errorf("fullchain signature %d -> %d: %w", i, i+1, err)
		}
	}
	return nil
}

func sameCertificates(got, want []*x509.Certificate) error {
	if len(got) != len(want) {
		return fmt.Errorf("chain has %d certificates, fullchain has %d", len(got), len(want))
	}
	for i := range got {
		if !bytes.Equal(got[i].Raw, want[i].Raw) {
			return fmt.Errorf("chain certificate %d differs from fullchain", i)
		}
	}
	return nil
}
