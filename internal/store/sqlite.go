package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

//go:embed schema.sql
var schemaFS embed.FS

const schemaVersion = 2

// SQLiteStore is the production Store implementation.
type SQLiteStore struct {
	db *sql.DB
}

// Open prepares a SQLite store rooted at path. The caller owns Close.
func Open(path string) (*SQLiteStore, error) {
	if path == "" {
		return nil, invalidf("store: empty database path")
	}
	if path != ":memory:" && !strings.Contains(path, "mode=memory") {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("store: create data directory: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	// SQLite has a single writer. Serialising connections also keeps the
	// PRAGMA settings (notably foreign_keys) consistent for every query.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode = WAL",
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA synchronous = NORMAL",
	} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("store: %s: %w", pragma, err)
		}
	}
	return &SQLiteStore{db: db}, nil
}

// Close releases the underlying database handle.
func (s *SQLiteStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Migrate applies embedded schema migrations.
func (s *SQLiteStore) Migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("store: create migrations table: %w", err)
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}
	if current >= schemaVersion {
		return nil
	}
	raw, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		return fmt.Errorf("store: read embedded schema: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range splitStatements(string(raw)) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("store: apply migration: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`, schemaVersion, formatTime(time.Now())); err != nil {
		return fmt.Errorf("store: record migration: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit migration: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		return fmt.Errorf("store: set user_version: %w", err)
	}
	return nil
}

func splitStatements(schema string) []string {
	lines := strings.Split(schema, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		cleaned = append(cleaned, line)
	}
	var out []string
	for _, stmt := range strings.Split(strings.Join(cleaned, "\n"), ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt != "" {
			out = append(out, stmt)
		}
	}
	return out
}

// Snapshot writes a consistent copy of the database using VACUUM INTO.
func (s *SQLiteStore) Snapshot(ctx context.Context, dest string) error {
	if dest == "" {
		return invalidf("store: empty snapshot path")
	}
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("store: snapshot destination %s already exists", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("store: stat snapshot destination: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return fmt.Errorf("store: create snapshot directory: %w", err)
	}
	quoted := strings.ReplaceAll(dest, "'", "''")
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", quoted)); err != nil {
		_ = os.Remove(dest)
		return fmt.Errorf("store: snapshot: %w", err)
	}
	if err := os.Chmod(dest, 0o600); err != nil {
		return fmt.Errorf("store: chmod snapshot: %w", err)
	}
	return nil
}

// SchemaVersion returns the highest applied migration version.
func (s *SQLiteStore) SchemaVersion(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, ErrClosed
	}
	var version int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
		return 0, fmt.Errorf("store: read schema version: %w", err)
	}
	return version, nil
}

// IntegrityCheck verifies the database page structure and foreign keys. It is
// used by the recovery drill before trusting a restored snapshot.
func (s *SQLiteStore) IntegrityCheck(ctx context.Context) error {
	if s == nil || s.db == nil {
		return ErrClosed
	}
	var result string
	if err := s.db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
		return fmt.Errorf("store: integrity check: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("store: integrity check: %s", result)
	}
	rows, err := s.db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("store: foreign key check: %w", err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return fmt.Errorf("store: foreign key check columns: %w", err)
	}
	if rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			return fmt.Errorf("store: foreign key check scan: %w", err)
		}
		return fmt.Errorf("store: foreign key violation: %v", values)
	}
	return rows.Err()
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse(time.RFC3339, s)
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("parse time %q: %w", s, err)
	}
	return t.UTC(), nil
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return formatTime(*t)
}

func nullableTime(v sql.NullString) (*time.Time, error) {
	if !v.Valid || v.String == "" {
		return nil, nil
	}
	t, err := parseTime(v.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func newID(prefix string) string {
	var raw [10]byte
	_, _ = rand.Read(raw[:])
	return prefix + fmt.Sprintf("%x", raw[:])
}

func protocolChallenge(s string) protocol.ChallengeType { return protocol.ChallengeType(s) }
func protocolKeyType(s string) protocol.KeyType         { return protocol.KeyType(s) }

// CreateAccount implements Store.
func (s *SQLiteStore) CreateAccount(ctx context.Context, a *model.ACMEAccount) error {
	if a == nil || a.ID == "" {
		return invalidf("store: account requires an id")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO acme_accounts
		(id, ca_name, directory_url, email, account_key_enc_path, kid, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.CAName, a.DirectoryURL, a.Email, a.AccountKeyEncPath, a.KID, a.Status, formatTime(a.CreatedAt))
	return mapErr(err)
}

// GetAccount implements Store.
func (s *SQLiteStore) GetAccount(ctx context.Context, id string) (*model.ACMEAccount, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, ca_name, directory_url, email, account_key_enc_path, kid, status, created_at FROM acme_accounts WHERE id = ?`, id)
	return scanAccount(row)
}

// FindAccountByCAEmail implements Store. ACME accounts are unique per
// (CA, email) pair, matching the issuer's account-reuse rule.
func (s *SQLiteStore) FindAccountByCAEmail(ctx context.Context, caName, email string) (*model.ACMEAccount, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, ca_name, directory_url, email, account_key_enc_path, kid, status, created_at
		FROM acme_accounts WHERE ca_name = ? AND email = ? ORDER BY created_at LIMIT 1`, caName, email)
	return scanAccount(row)
}

// UpdateAccount implements Store. It rewrites the mutable account material
// (key path, KID, status) while keeping the primary key stable.
func (s *SQLiteStore) UpdateAccount(ctx context.Context, a *model.ACMEAccount) error {
	if a == nil || a.ID == "" {
		return invalidf("store: account requires an id")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE acme_accounts SET
		ca_name = ?, directory_url = ?, email = ?, account_key_enc_path = ?, kid = ?, status = ?
		WHERE id = ?`,
		a.CAName, a.DirectoryURL, a.Email, a.AccountKeyEncPath, a.KID, a.Status, a.ID)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanAccount(scanner interface{ Scan(...any) error }) (*model.ACMEAccount, error) {
	var a model.ACMEAccount
	var created string
	if err := scanner.Scan(&a.ID, &a.CAName, &a.DirectoryURL, &a.Email, &a.AccountKeyEncPath, &a.KID, &a.Status, &created); err != nil {
		return nil, mapErr(err)
	}
	t, err := parseTime(created)
	if err != nil {
		return nil, err
	}
	a.CreatedAt = t
	return &a, nil
}

// CreateOrder implements Store.
func (s *SQLiteStore) CreateOrder(ctx context.Context, o *model.Order) error {
	if o == nil || o.ID == "" {
		return invalidf("store: order requires an id")
	}
	domains := o.Domains
	if domains == nil {
		domains = []string{}
	}
	encoded, err := json.Marshal(domains)
	if err != nil {
		return fmt.Errorf("store: marshal order domains: %w", err)
	}
	now := time.Now()
	if o.CreatedAt.IsZero() {
		o.CreatedAt = now
	}
	if o.UpdatedAt.IsZero() {
		o.UpdatedAt = o.CreatedAt
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO orders
		(id, account_id, domains_json, challenge_type, status, acme_order_url, error, attempts, idempotency_key, trigger, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		o.ID, o.AccountID, string(encoded), o.ChallengeType, o.Status, o.ACMEOrderURL, o.Error, o.Attempts, o.IdempotencyKey, o.Trigger,
		formatTime(o.CreatedAt), formatTime(o.UpdatedAt))
	return mapErr(err)
}

// UpdateOrder implements Store.
func (s *SQLiteStore) UpdateOrder(ctx context.Context, o *model.Order) error {
	if o == nil || o.ID == "" {
		return invalidf("store: order requires an id")
	}
	domains := o.Domains
	if domains == nil {
		domains = []string{}
	}
	encoded, err := json.Marshal(domains)
	if err != nil {
		return fmt.Errorf("store: marshal order domains: %w", err)
	}
	if o.UpdatedAt.IsZero() {
		o.UpdatedAt = time.Now()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE orders SET
		account_id = ?, domains_json = ?, challenge_type = ?, status = ?, acme_order_url = ?, error = ?, attempts = ?, idempotency_key = ?, trigger = ?, updated_at = ?
		WHERE id = ?`,
		o.AccountID, string(encoded), o.ChallengeType, o.Status, o.ACMEOrderURL, o.Error, o.Attempts, o.IdempotencyKey, o.Trigger,
		formatTime(o.UpdatedAt), o.ID)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const orderColumns = `id, account_id, domains_json, challenge_type, status, acme_order_url, error, attempts, idempotency_key, trigger, created_at, updated_at`

func scanOrder(scanner interface{ Scan(...any) error }) (*model.Order, error) {
	var o model.Order
	var domains, challenge, status, trigger, created, updated string
	if err := scanner.Scan(&o.ID, &o.AccountID, &domains, &challenge, &status, &o.ACMEOrderURL, &o.Error, &o.Attempts, &o.IdempotencyKey, &trigger, &created, &updated); err != nil {
		return nil, mapErr(err)
	}
	if err := json.Unmarshal([]byte(domains), &o.Domains); err != nil {
		return nil, fmt.Errorf("store: decode order domains: %w", err)
	}
	o.ChallengeType = protocolChallenge(challenge)
	o.Status = model.OrderStatus(status)
	o.Trigger = model.OrderTrigger(trigger)
	var err error
	if o.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if o.UpdatedAt, err = parseTime(updated); err != nil {
		return nil, err
	}
	return &o, nil
}

// GetOrder implements Store.
func (s *SQLiteStore) GetOrder(ctx context.Context, id string) (*model.Order, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+orderColumns+` FROM orders WHERE id = ?`, id)
	return scanOrder(row)
}

// ListRunnableOrders implements Store.
func (s *SQLiteStore) ListRunnableOrders(ctx context.Context, limit int) ([]*model.Order, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+orderColumns+` FROM orders WHERE status IN ('queued','awaiting_dns') ORDER BY created_at ASC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list runnable orders: %w", err)
	}
	return collectRows(rows, scanOrder)
}

// SaveVersion implements Store. The logical certificate must already exist;
// use SaveCertificateVersion to create it atomically with its first version.
func (s *SQLiteStore) SaveVersion(ctx context.Context, v *model.CertificateVersion) (*model.Certificate, error) {
	if v == nil || v.CertificateID == "" {
		return nil, invalidf("store: version requires a certificate id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin save version: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM certificates WHERE id = ?`, v.CertificateID).Scan(&exists); err != nil {
		return nil, mapErr(err)
	}
	if err := saveVersionTx(ctx, tx, v); err != nil {
		return nil, err
	}
	cert, err := getCertificateTx(ctx, tx, v.CertificateID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit save version: %w", err)
	}
	return cert, nil
}

// SaveCertificateVersion implements Store. It creates the logical certificate
// and its SANs on first use, then inserts the immutable version and switches
// the current pointer in one transaction.
func (s *SQLiteStore) SaveCertificateVersion(ctx context.Context, in CertificateVersionInput) (*model.Certificate, error) {
	if in.Certificate == nil || in.Certificate.ID == "" {
		return nil, invalidf("store: certificate requires an id")
	}
	if in.Version == nil {
		return nil, invalidf("store: version is required")
	}
	cert := in.Certificate
	v := in.Version
	if v.Version < 0 {
		return nil, fmt.Errorf("store: invalid version %d", v.Version)
	}
	if cert.Serial == "" {
		cert.Serial = v.Serial
	}
	if cert.FingerprintSHA256 == "" {
		cert.FingerprintSHA256 = v.FingerprintSHA256
	}
	if cert.NotBefore.IsZero() {
		cert.NotBefore = v.NotBefore
	}
	if cert.NotAfter.IsZero() {
		cert.NotAfter = v.NotAfter
	}
	now := time.Now()
	if cert.CreatedAt.IsZero() {
		cert.CreatedAt = now
	}
	cert.UpdatedAt = now
	if cert.Status == "" {
		cert.Status = model.CertificateActive
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin save certificate: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM certificates WHERE id = ?`, cert.ID).Scan(&exists)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if len(in.Names) == 0 {
			return nil, invalidf("store: new certificate requires names")
		}
		var orderID any
		if cert.OrderID != "" {
			orderID = cert.OrderID
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO certificates
			(id, primary_domain, key_type, issuer, serial, fingerprint_sha256, not_before, not_after, status, current_version, order_id, created_at, updated_at, revoked_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
			cert.ID, cert.PrimaryDomain, cert.KeyType, cert.Issuer, cert.Serial, cert.FingerprintSHA256,
			formatTime(cert.NotBefore), formatTime(cert.NotAfter), cert.Status, orderID,
			formatTime(cert.CreatedAt), formatTime(cert.UpdatedAt), nullTime(cert.RevokedAt)); err != nil {
			return nil, mapErr(err)
		}
		if err := replaceNamesTx(ctx, tx, cert.ID, in.Names); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, mapErr(err)
	default:
		if _, err := tx.ExecContext(ctx, `UPDATE certificates SET primary_domain = ?, key_type = ?, issuer = ?, updated_at = ? WHERE id = ?`,
			cert.PrimaryDomain, cert.KeyType, cert.Issuer, formatTime(cert.UpdatedAt), cert.ID); err != nil {
			return nil, mapErr(err)
		}
		if in.Names != nil {
			if len(in.Names) == 0 {
				return nil, invalidf("store: certificate names must not be empty")
			}
			if err := replaceNamesTx(ctx, tx, cert.ID, in.Names); err != nil {
				return nil, err
			}
		}
	}

	if err := saveVersionTx(ctx, tx, v); err != nil {
		return nil, err
	}
	updated, err := getCertificateTx(ctx, tx, cert.ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit save certificate: %w", err)
	}
	cert.CurrentVersion = updated.CurrentVersion
	cert.Serial = updated.Serial
	cert.FingerprintSHA256 = updated.FingerprintSHA256
	cert.NotBefore = updated.NotBefore
	cert.NotAfter = updated.NotAfter
	return updated, nil
}

func replaceNamesTx(ctx context.Context, tx *sql.Tx, certID string, names []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM certificate_names WHERE certificate_id = ?`, certID); err != nil {
		return fmt.Errorf("store: clear certificate names: %w", err)
	}
	for _, raw := range names {
		name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
		if name == "" {
			continue
		}
		wildcard := 0
		if strings.HasPrefix(name, "*.") {
			wildcard = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO certificate_names(certificate_id, name, is_wildcard) VALUES (?, ?, ?)`, certID, name, wildcard); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

func saveVersionTx(ctx context.Context, tx *sql.Tx, v *model.CertificateVersion) error {
	if v.Version == 0 {
		var next int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM certificate_versions WHERE certificate_id = ?`, v.CertificateID).Scan(&next); err != nil {
			return fmt.Errorf("store: next version: %w", err)
		}
		v.Version = next
	}
	if v.Version <= 0 {
		return fmt.Errorf("store: invalid version %d", v.Version)
	}
	if v.ID == "" {
		v.ID = newID("cv_")
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = time.Now()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE certificate_versions SET is_current = 0 WHERE certificate_id = ? AND is_current = 1`, v.CertificateID); err != nil {
		return fmt.Errorf("store: clear current version: %w", err)
	}
	var orderID any
	if v.OrderID != "" {
		orderID = v.OrderID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO certificate_versions
		(id, certificate_id, version, cert_pem_path, chain_pem_path, fullchain_pem_path, privkey_enc_path, key_wrap,
		 serial, fingerprint_sha256, not_before, not_after, issued_at, order_id, is_current, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`,
		v.ID, v.CertificateID, v.Version, v.CertPEMPath, v.ChainPEMPath, v.FullchainPEMPath, v.PrivKeyEncPath, v.KeyWrap,
		v.Serial, v.FingerprintSHA256, formatTime(v.NotBefore), formatTime(v.NotAfter), formatTime(v.IssuedAt), orderID, formatTime(v.CreatedAt)); err != nil {
		return mapErr(err)
	}
	res, err := tx.ExecContext(ctx, `UPDATE certificates SET current_version = ?, serial = ?, fingerprint_sha256 = ?, not_before = ?, not_after = ?, updated_at = ? WHERE id = ?`,
		v.Version, v.Serial, v.FingerprintSHA256, formatTime(v.NotBefore), formatTime(v.NotAfter), formatTime(time.Now()), v.CertificateID)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const certificateColumns = `id, primary_domain, key_type, issuer, serial, fingerprint_sha256, not_before, not_after, status, current_version, order_id, created_at, updated_at, revoked_at`

func scanCertificate(scanner interface{ Scan(...any) error }) (*model.Certificate, error) {
	var c model.Certificate
	var keyType, status, notBefore, notAfter, created, updated string
	var orderID, revoked sql.NullString
	if err := scanner.Scan(&c.ID, &c.PrimaryDomain, &keyType, &c.Issuer, &c.Serial, &c.FingerprintSHA256,
		&notBefore, &notAfter, &status, &c.CurrentVersion, &orderID, &created, &updated, &revoked); err != nil {
		return nil, mapErr(err)
	}
	c.KeyType = protocolKeyType(keyType)
	c.Status = model.CertificateStatus(status)
	if orderID.Valid {
		c.OrderID = orderID.String
	}
	var err error
	if c.NotBefore, err = parseTime(notBefore); err != nil {
		return nil, err
	}
	if c.NotAfter, err = parseTime(notAfter); err != nil {
		return nil, err
	}
	if c.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if c.UpdatedAt, err = parseTime(updated); err != nil {
		return nil, err
	}
	if c.RevokedAt, err = nullableTime(revoked); err != nil {
		return nil, err
	}
	return &c, nil
}

func getCertificateTx(ctx context.Context, tx *sql.Tx, id string) (*model.Certificate, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+certificateColumns+` FROM certificates WHERE id = ?`, id)
	return scanCertificate(row)
}

// GetCertificate implements Store.
func (s *SQLiteStore) GetCertificate(ctx context.Context, id string) (*model.Certificate, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+certificateColumns+` FROM certificates WHERE id = ?`, id)
	return scanCertificate(row)
}

const versionColumns = `id, certificate_id, version, cert_pem_path, chain_pem_path, fullchain_pem_path, privkey_enc_path, key_wrap, serial, fingerprint_sha256, not_before, not_after, issued_at, order_id, is_current, created_at`

func scanVersion(scanner interface{ Scan(...any) error }) (*model.CertificateVersion, error) {
	var v model.CertificateVersion
	var notBefore, notAfter, issued, created string
	var orderID sql.NullString
	var current int
	if err := scanner.Scan(&v.ID, &v.CertificateID, &v.Version, &v.CertPEMPath, &v.ChainPEMPath, &v.FullchainPEMPath, &v.PrivKeyEncPath, &v.KeyWrap,
		&v.Serial, &v.FingerprintSHA256, &notBefore, &notAfter, &issued, &orderID, &current, &created); err != nil {
		return nil, mapErr(err)
	}
	v.IsCurrent = current == 1
	if orderID.Valid {
		v.OrderID = orderID.String
	}
	var err error
	if v.NotBefore, err = parseTime(notBefore); err != nil {
		return nil, err
	}
	if v.NotAfter, err = parseTime(notAfter); err != nil {
		return nil, err
	}
	if v.IssuedAt, err = parseTime(issued); err != nil {
		return nil, err
	}
	if v.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	return &v, nil
}

// GetCurrentVersion implements Store.
func (s *SQLiteStore) GetCurrentVersion(ctx context.Context, certID string) (*model.CertificateVersion, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+versionColumns+` FROM certificate_versions WHERE certificate_id = ? AND is_current = 1`, certID)
	return scanVersion(row)
}

// ListVersions implements Store.
func (s *SQLiteStore) ListVersions(ctx context.Context, certID string) ([]*model.CertificateVersion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+versionColumns+` FROM certificate_versions WHERE certificate_id = ? ORDER BY version DESC`, certID)
	if err != nil {
		return nil, fmt.Errorf("store: list versions: %w", err)
	}
	return collectRows(rows, scanVersion)
}

// DeleteVersion implements Store. The current version cannot be deleted.
func (s *SQLiteStore) DeleteVersion(ctx context.Context, versionID string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM certificate_versions WHERE id = ? AND is_current = 0`, versionID)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT is_current FROM certificate_versions WHERE id = ?`, versionID).Scan(&current); err != nil {
		return mapErr(err)
	}
	return fmt.Errorf("%w: version %s is current", ErrConflict, versionID)
}

// ListCertificateNames implements Store.
func (s *SQLiteStore) ListCertificateNames(ctx context.Context, certID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM certificate_names WHERE certificate_id = ? ORDER BY name`, certID)
	if err != nil {
		return nil, fmt.Errorf("store: list certificate names: %w", err)
	}
	return collectRows(rows, scanString)
}

// SetCertificateStatus implements Store.
func (s *SQLiteStore) SetCertificateStatus(ctx context.Context, certID string, status model.CertificateStatus, revokedAt *time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE certificates SET status = ?, revoked_at = ?, updated_at = ? WHERE id = ?`,
		status, nullTime(revokedAt), formatTime(time.Now()), certID)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FindCertificatesForName implements Store.
func (s *SQLiteStore) FindCertificatesForName(ctx context.Context, name string) ([]*model.Certificate, error) {
	name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	candidates := []string{name}
	if !strings.HasPrefix(name, "*.") {
		if dot := strings.Index(name, "."); dot > 0 && dot < len(name)-1 {
			candidates = append(candidates, "*."+name[dot+1:])
		}
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(candidates)), ",")
	args := make([]any, 0, len(candidates)+1)
	args = append(args, formatTime(time.Now()))
	for _, c := range candidates {
		args = append(args, c)
	}
	// #nosec G202 -- fragment is built from internal constants and values are bound
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT `+certificateColumns+`
		FROM certificates c
		JOIN certificate_names n ON n.certificate_id = c.id
		WHERE c.status = 'active' AND c.not_after > ? AND n.name IN (`+placeholders+`)
		ORDER BY c.not_after ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: find certificates for name: %w", err)
	}
	return collectRows(rows, scanCertificate)
}

// ListExpiring implements Store.
func (s *SQLiteStore) ListExpiring(ctx context.Context, before time.Time) ([]*model.Certificate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+certificateColumns+` FROM certificates WHERE status = 'active' AND not_after <= ? ORDER BY not_after ASC`, formatTime(before))
	if err != nil {
		return nil, fmt.Errorf("store: list expiring: %w", err)
	}
	return collectRows(rows, scanCertificate)
}

const agentColumns = `id, name, signing_public_key, encryption_public_key, status, version, created_at, last_seen_at, revoked_at`

func scanAgent(scanner interface{ Scan(...any) error }) (*model.Agent, error) {
	var a model.Agent
	var status, created string
	var lastSeen, revoked sql.NullString
	if err := scanner.Scan(&a.ID, &a.Name, &a.SigningPublicKey, &a.EncryptionPublicKey, &status, &a.Version, &created, &lastSeen, &revoked); err != nil {
		return nil, mapErr(err)
	}
	a.Status = model.AgentStatus(status)
	var err error
	if a.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if a.LastSeenAt, err = nullableTime(lastSeen); err != nil {
		return nil, err
	}
	if a.RevokedAt, err = nullableTime(revoked); err != nil {
		return nil, err
	}
	return &a, nil
}

// CreateAgent implements Store.
func (s *SQLiteStore) CreateAgent(ctx context.Context, a *model.Agent) error {
	if a == nil || a.ID == "" {
		return invalidf("store: agent requires an id")
	}
	if a.Status == "" {
		a.Status = model.AgentActive
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO agents
		(id, name, signing_public_key, encryption_public_key, status, version, created_at, last_seen_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Name, a.SigningPublicKey, a.EncryptionPublicKey, a.Status, a.Version, formatTime(a.CreatedAt), nullTime(a.LastSeenAt), nullTime(a.RevokedAt))
	return mapErr(err)
}

// GetAgent implements Store.
func (s *SQLiteStore) GetAgent(ctx context.Context, id string) (*model.Agent, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+agentColumns+` FROM agents WHERE id = ?`, id)
	return scanAgent(row)
}

// CreateGrant implements Store.
func (s *SQLiteStore) CreateGrant(ctx context.Context, g *model.AgentDomainGrant) error {
	if g == nil || g.AgentID == "" || g.DomainPattern == "" {
		return invalidf("store: grant requires an agent and pattern")
	}
	if g.CreatedAt.IsZero() {
		g.CreatedAt = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_domain_grants(agent_id, domain_pattern, created_at, created_by) VALUES (?, ?, ?, ?)`,
		g.AgentID, strings.ToLower(strings.TrimSuffix(g.DomainPattern, ".")), formatTime(g.CreatedAt), g.CreatedBy)
	return mapErr(err)
}

// ListGrants implements Store.
func (s *SQLiteStore) ListGrants(ctx context.Context, agentID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT domain_pattern FROM agent_domain_grants WHERE agent_id = ? ORDER BY domain_pattern`, agentID)
	if err != nil {
		return nil, fmt.Errorf("store: list grants: %w", err)
	}
	return collectRows(rows, scanString)
}

// CreateToken implements Store.
func (s *SQLiteStore) CreateToken(ctx context.Context, t *model.AgentToken) error {
	if t == nil || t.ID == "" || len(t.TokenHash) == 0 {
		return invalidf("store: token requires an id and hash")
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_tokens
		(id, agent_id, kind, family_id, token_hash, expires_at, used_at, revoked_at, replaced_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.AgentID, t.Kind, t.FamilyID, t.TokenHash, formatTime(t.ExpiresAt), nullTime(t.UsedAt), nullTime(t.RevokedAt), t.ReplacedBy, formatTime(t.CreatedAt))
	return mapErr(err)
}

// UseEnrollToken implements Store. It validates the expected agent name inside
// the same transaction that consumes the token, so a name mismatch (typically a
// typo in agent_name) returns ErrEnrollNameMismatch without burning the
// one-time token.
func (s *SQLiteStore) UseEnrollToken(ctx context.Context, hash []byte, expectedName string, now time.Time) (*model.Agent, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin enroll: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var id, agentID, expires string
	var used, revoked sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT id, agent_id, expires_at, used_at, revoked_at FROM agent_tokens WHERE token_hash = ? AND kind = 'enroll'`, hash).
		Scan(&id, &agentID, &expires, &used, &revoked)
	if err != nil {
		return nil, mapErr(err)
	}
	expiresAt, err := parseTime(expires)
	if err != nil {
		return nil, err
	}
	if used.Valid || revoked.Valid || !expiresAt.After(now.UTC()) {
		return nil, ErrNotFound
	}
	agent, err := getAgentTx(ctx, tx, agentID)
	if err != nil {
		return nil, err
	}
	if agent.Status != model.AgentActive {
		return nil, ErrNotFound
	}
	if expectedName != "" && expectedName != agent.Name {
		return nil, ErrEnrollNameMismatch
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_tokens SET used_at = ? WHERE id = ?`, formatTime(now), id); err != nil {
		return nil, fmt.Errorf("store: mark enroll token used: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit enroll: %w", err)
	}
	return agent, nil
}

func getAgentTx(ctx context.Context, tx *sql.Tx, id string) (*model.Agent, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+agentColumns+` FROM agents WHERE id = ?`, id)
	return scanAgent(row)
}

// RotateRefreshToken implements Store. Reusing a consumed refresh token revokes
// the whole token family and the agent (DESIGN §6.6).
func (s *SQLiteStore) RotateRefreshToken(ctx context.Context, oldHash, newHash []byte, now time.Time) (*model.Agent, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin refresh: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var id, agentID, familyID, expires, created string
	var used, revoked sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT id, agent_id, family_id, expires_at, created_at, used_at, revoked_at
		FROM agent_tokens WHERE token_hash = ? AND kind = 'refresh'`, oldHash).
		Scan(&id, &agentID, &familyID, &expires, &created, &used, &revoked)
	if err != nil {
		return nil, mapErr(err)
	}
	if used.Valid || revoked.Valid {
		if _, err := tx.ExecContext(ctx, `UPDATE agent_tokens SET revoked_at = ? WHERE family_id = ?`, formatTime(now), familyID); err != nil {
			return nil, fmt.Errorf("store: revoke token family: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET status = 'revoked', revoked_at = ? WHERE id = ?`, formatTime(now), agentID); err != nil {
			return nil, fmt.Errorf("store: revoke agent: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("store: commit refresh reuse: %w", err)
		}
		return nil, fmt.Errorf("%w: refresh token reuse", ErrNotFound)
	}
	expiresAt, err := parseTime(expires)
	if err != nil {
		return nil, err
	}
	createdAt, err := parseTime(created)
	if err != nil {
		return nil, err
	}
	if !expiresAt.After(now.UTC()) {
		return nil, ErrNotFound
	}
	agent, err := getAgentTx(ctx, tx, agentID)
	if err != nil {
		return nil, err
	}
	if agent.Status != model.AgentActive {
		return nil, ErrNotFound
	}
	lifetime := expiresAt.Sub(createdAt)
	if lifetime <= 0 {
		lifetime = 30 * 24 * time.Hour
	}
	newIDValue := newID("tok_")
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_tokens
		(id, agent_id, kind, family_id, token_hash, expires_at, created_at)
		VALUES (?, ?, 'refresh', ?, ?, ?, ?)`,
		newIDValue, agentID, familyID, newHash, formatTime(now.Add(lifetime)), formatTime(now)); err != nil {
		return nil, mapErr(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_tokens SET used_at = ?, replaced_by = ? WHERE id = ?`, formatTime(now), newIDValue, id); err != nil {
		return nil, fmt.Errorf("store: consume refresh token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit refresh: %w", err)
	}
	return agent, nil
}

// RecordReport implements Store.
func (s *SQLiteStore) RecordReport(ctx context.Context, r *model.AgentReport) error {
	if r == nil || r.AgentID == "" || r.CertificateID == "" {
		return invalidf("store: report requires agent and certificate")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_cert_reports
		(agent_id, certificate_id, version, fingerprint_sha256, installed_at, last_seen_at, reload_status, reload_error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(agent_id, certificate_id) DO UPDATE SET
			version = excluded.version,
			fingerprint_sha256 = excluded.fingerprint_sha256,
			installed_at = excluded.installed_at,
			last_seen_at = excluded.last_seen_at,
			reload_status = excluded.reload_status,
			reload_error = excluded.reload_error`,
		r.AgentID, r.CertificateID, r.Version, r.FingerprintSHA256, formatTime(r.InstalledAt), formatTime(r.LastSeenAt), r.ReloadStatus, r.ReloadError)
	return mapErr(err)
}

// SetAgentKeys implements Store. It records the public keys supplied at
// enrollment and optionally refreshes the reported agent version.
func (s *SQLiteStore) SetAgentKeys(ctx context.Context, id, signingPublicKey, encryptionPublicKey, version string, now time.Time) error {
	if id == "" || signingPublicKey == "" || encryptionPublicKey == "" {
		return invalidf("store: agent keys require an id and both public keys")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE agents
		SET signing_public_key = ?, encryption_public_key = ?, version = ?, last_seen_at = ?
		WHERE id = ?`,
		signingPublicKey, encryptionPublicKey, version, formatTime(now), id)
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchAgent implements Store.
func (s *SQLiteStore) TouchAgent(ctx context.Context, id string, now time.Time) error {
	if id == "" {
		return invalidf("store: agent id is required")
	}
	_, err := s.db.ExecContext(ctx, `UPDATE agents SET last_seen_at = ? WHERE id = ?`, formatTime(now), id)
	return mapErr(err)
}

// RevokeAgent implements Store. Every outstanding token is revoked together
// with the agent so access tokens fail the database status check immediately.
func (s *SQLiteStore) RevokeAgent(ctx context.Context, id string, now time.Time) error {
	if id == "" {
		return invalidf("store: agent id is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin revoke agent: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE agents SET status = 'revoked', revoked_at = ? WHERE id = ?`, formatTime(now), id)
	if err != nil {
		return fmt.Errorf("store: revoke agent: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("store: rows affected: %w", err)
	} else if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_tokens SET revoked_at = ? WHERE agent_id = ? AND revoked_at IS NULL`, formatTime(now), id); err != nil {
		return fmt.Errorf("store: revoke agent tokens: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit revoke agent: %w", err)
	}
	return nil
}

// ReplaceGrants implements Store. The whole grant set is replaced atomically,
// which matches the admin API's append/replace semantics.
func (s *SQLiteStore) ReplaceGrants(ctx context.Context, agentID string, patterns []string, createdBy string, now time.Time) error {
	if agentID == "" {
		return invalidf("store: agent id is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin grants: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM agents WHERE id = ?`, agentID).Scan(&exists); err != nil {
		return mapErr(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_domain_grants WHERE agent_id = ?`, agentID); err != nil {
		return fmt.Errorf("store: clear grants: %w", err)
	}
	if createdBy == "" {
		createdBy = "admin"
	}
	for _, pattern := range patterns {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if pattern == "" {
			return invalidf("store: grant pattern is empty")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_domain_grants (agent_id, domain_pattern, created_at, created_by)
			VALUES (?, ?, ?, ?)`, agentID, pattern, formatTime(now), createdBy); err != nil {
			return fmt.Errorf("store: insert grant %q: %w", pattern, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit grants: %w", err)
	}
	return nil
}
