package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func openTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "certwarden.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return s
}

func seedAccount(t *testing.T, s *SQLiteStore) *model.ACMEAccount {
	t.Helper()
	a := &model.ACMEAccount{
		ID:                "acct_1",
		CAName:            "letsencrypt",
		DirectoryURL:      "https://acme.example/directory",
		Email:             "ops@example.com",
		AccountKeyEncPath: "/data/acme/key.pem.enc",
		KID:               "kid",
		Status:            "active",
		CreatedAt:         time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := s.CreateAccount(context.Background(), a); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	return a
}

func certVersionInput(certID string, version int, fingerprint string, names []string) CertificateVersionInput {
	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	return CertificateVersionInput{
		Certificate: &model.Certificate{
			ID:                certID,
			PrimaryDomain:     "example.com",
			KeyType:           protocol.KeyTypeECDSAP256,
			Issuer:            "Test CA",
			Serial:            fingerprint,
			FingerprintSHA256: fingerprint,
			NotBefore:         now,
			NotAfter:          now.Add(90 * 24 * time.Hour),
			Status:            model.CertificateActive,
			CreatedAt:         now,
			UpdatedAt:         now,
		},
		Names: names,
		Version: &model.CertificateVersion{
			CertificateID:     certID,
			Version:           version,
			CertPEMPath:       "/data/certs/" + certID + "/cert.pem",
			ChainPEMPath:      "/data/certs/" + certID + "/chain.pem",
			FullchainPEMPath:  "/data/certs/" + certID + "/fullchain.pem",
			PrivKeyEncPath:    "/data/certs/" + certID + "/privkey.pem.enc",
			KeyWrap:           "aes-256-gcm:v1",
			Serial:            fingerprint,
			FingerprintSHA256: fingerprint,
			NotBefore:         now,
			NotAfter:          now.Add(90 * 24 * time.Hour),
			IssuedAt:          now,
			CreatedAt:         now,
		},
	}
}

func TestMigrateIdempotent(t *testing.T) {
	s := openTestStore(t)
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	var fk int
	if err := s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fk)
	}
	var version int
	if err := s.db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatalf("migration version: %v", err)
	}
	if version != 2 {
		t.Fatalf("schema version = %d, want 2", version)
	}
	var userVersion int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&userVersion); err != nil {
		t.Fatalf("user_version: %v", err)
	}
	if userVersion != 2 {
		t.Fatalf("user_version = %d, want 2", userVersion)
	}
	for _, table := range []string{"certificates", "certificate_versions", "certificate_names", "orders", "agents", "agent_tokens"} {
		var name string
		err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err != nil {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}
}

func TestOrderCRUD(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	seedAccount(t, s)
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	o := &model.Order{
		ID:            "ord_1",
		AccountID:     "acct_1",
		Domains:       []string{"example.com", "*.example.com"},
		ChallengeType: protocol.ChallengeDNS01,
		Status:        model.OrderQueued,
		Trigger:       model.OrderTriggerManual,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.CreateOrder(ctx, o); err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	if err := s.CreateOrder(ctx, o); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate CreateOrder error = %v, want ErrConflict", err)
	}
	got, err := s.GetOrder(ctx, o.ID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if len(got.Domains) != 2 || got.Domains[0] != "example.com" || got.ChallengeType != protocol.ChallengeDNS01 {
		t.Fatalf("order roundtrip = %+v", got)
	}
	got.Status = model.OrderProcessing
	got.Attempts = 2
	got.Error = "retry"
	got.UpdatedAt = now.Add(time.Minute)
	if err := s.UpdateOrder(ctx, got); err != nil {
		t.Fatalf("UpdateOrder: %v", err)
	}
	got2, err := s.GetOrder(ctx, o.ID)
	if err != nil {
		t.Fatalf("GetOrder after update: %v", err)
	}
	if got2.Status != model.OrderProcessing || got2.Attempts != 2 || got2.Error != "retry" {
		t.Fatalf("order update = %+v", got2)
	}
	runnable, err := s.ListRunnableOrders(ctx, 10)
	if err != nil {
		t.Fatalf("ListRunnableOrders: %v", err)
	}
	if len(runnable) != 0 {
		t.Fatalf("processing order must not be runnable: %+v", runnable)
	}
	if _, err := s.GetOrder(ctx, "ord_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing order error = %v, want ErrNotFound", err)
	}
}

func TestSaveCertificateVersionAndSwitchCurrent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	const certID = "cert_0123456789abcdefghij"
	v1 := certVersionInput(certID, 1, "fp1", []string{"example.com", "*.example.com"})
	cert, err := s.SaveCertificateVersion(ctx, v1)
	if err != nil {
		t.Fatalf("SaveCertificateVersion v1: %v", err)
	}
	if cert.ID != certID || cert.CurrentVersion != 1 || cert.Status != model.CertificateActive {
		t.Fatalf("cert = %+v", cert)
	}
	cur, err := s.GetCurrentVersion(ctx, certID)
	if err != nil {
		t.Fatalf("GetCurrentVersion: %v", err)
	}
	if cur.Version != 1 || !cur.IsCurrent {
		t.Fatalf("current version = %+v", cur)
	}
	names, err := s.ListCertificateNames(ctx, certID)
	if err != nil {
		t.Fatalf("ListCertificateNames: %v", err)
	}
	if strings.Join(names, ",") != "*.example.com,example.com" {
		t.Fatalf("names = %v", names)
	}

	v2 := certVersionInput(certID, 2, "fp2", []string{"example.com", "*.example.com"})
	v2.Version.ID = "cv_2"
	cert, err = s.SaveCertificateVersion(ctx, v2)
	if err != nil {
		t.Fatalf("SaveCertificateVersion v2: %v", err)
	}
	if cert.CurrentVersion != 2 || cert.FingerprintSHA256 != "fp2" {
		t.Fatalf("cert after v2 = %+v", cert)
	}
	versions, err := s.ListVersions(ctx, certID)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != 2 || versions[1].Version != 1 {
		t.Fatalf("versions = %+v", versions)
	}
	if versions[0].IsCurrent != true || versions[1].IsCurrent != false {
		t.Fatalf("current flags = %+v", versions)
	}
}

func TestSaveVersionRequiresCertificate(t *testing.T) {
	s := openTestStore(t)
	in := certVersionInput("cert_0123456789abcdefghij", 1, "fp", []string{"example.com"})
	_, err := s.SaveVersion(context.Background(), in.Version)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("SaveVersion error = %v, want ErrNotFound", err)
	}
}

func TestSaveVersionExistingCertificate(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	const certID = "cert_0123456789abcdefghij"
	if _, err := s.SaveCertificateVersion(ctx, certVersionInput(certID, 1, "fp1", []string{"example.com"})); err != nil {
		t.Fatalf("save v1: %v", err)
	}
	v2 := certVersionInput(certID, 2, "fp2", []string{"example.com"}).Version
	v2.ID = "cv_two"
	cert, err := s.SaveVersion(ctx, v2)
	if err != nil {
		t.Fatalf("SaveVersion: %v", err)
	}
	if cert.CurrentVersion != 2 || cert.FingerprintSHA256 != "fp2" {
		t.Fatalf("cert = %+v", cert)
	}
	cur, err := s.GetCurrentVersion(ctx, certID)
	if err != nil {
		t.Fatalf("GetCurrentVersion: %v", err)
	}
	if cur.Version != 2 || cur.ID != "cv_two" {
		t.Fatalf("current = %+v", cur)
	}
}

func TestAccountConflictsAndNotFound(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	a := seedAccount(t, s)
	if err := s.CreateAccount(ctx, a); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate account error = %v, want ErrConflict", err)
	}
	if _, err := s.GetAccount(ctx, "acct_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing account error = %v, want ErrNotFound", err)
	}
	got, err := s.GetAccount(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	if got.Email != a.Email || got.KID != a.KID {
		t.Fatalf("account = %+v", got)
	}
}

func TestSaveCertificateVersionDuplicateRollsBack(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	const certID = "cert_0123456789abcdefghij"
	if _, err := s.SaveCertificateVersion(ctx, certVersionInput(certID, 1, "fp1", []string{"example.com"})); err != nil {
		t.Fatalf("save v1: %v", err)
	}
	dup := certVersionInput(certID, 1, "fp9", []string{"example.com"})
	if _, err := s.SaveCertificateVersion(ctx, dup); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate version error = %v, want ErrConflict", err)
	}
	cur, err := s.GetCurrentVersion(ctx, certID)
	if err != nil {
		t.Fatalf("GetCurrentVersion: %v", err)
	}
	if cur.Version != 1 || cur.FingerprintSHA256 != "fp1" {
		t.Fatalf("current changed after rollback: %+v", cur)
	}
}

func TestFindCertificatesForName(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	const certID = "cert_0123456789abcdefghij"
	if _, err := s.SaveCertificateVersion(ctx, certVersionInput(certID, 1, "fp", []string{"example.com", "*.example.com"})); err != nil {
		t.Fatalf("save: %v", err)
	}
	for _, name := range []string{"example.com", "www.example.com", "EXAMPLE.COM"} {
		got, err := s.FindCertificatesForName(ctx, name)
		if err != nil {
			t.Fatalf("FindCertificatesForName(%q): %v", name, err)
		}
		if len(got) != 1 || got[0].ID != certID {
			t.Fatalf("FindCertificatesForName(%q) = %+v", name, got)
		}
	}
	for _, name := range []string{"a.b.example.com", "example.org"} {
		got, err := s.FindCertificatesForName(ctx, name)
		if err != nil {
			t.Fatalf("FindCertificatesForName(%q): %v", name, err)
		}
		if len(got) != 0 {
			t.Fatalf("FindCertificatesForName(%q) = %+v, want none", name, got)
		}
	}
	if err := s.SetCertificateStatus(ctx, certID, model.CertificateRevoked, timePtr(time.Now().UTC())); err != nil {
		t.Fatalf("SetCertificateStatus: %v", err)
	}
	got, err := s.FindCertificatesForName(ctx, "www.example.com")
	if err != nil {
		t.Fatalf("Find after revoke: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("revoked certificate returned: %+v", got)
	}
}

func TestCertificateStatusCounts(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	const activeID = "cert_0123456789abcdefghij"
	const revokedID = "cert_0123456789abcdefghik"
	if _, err := s.SaveCertificateVersion(ctx, certVersionInput(activeID, 1, "fp-active", []string{"active.example.com"})); err != nil {
		t.Fatalf("save active: %v", err)
	}
	if _, err := s.SaveCertificateVersion(ctx, certVersionInput(revokedID, 1, "fp-revoked", []string{"revoked.example.com"})); err != nil {
		t.Fatalf("save revoked: %v", err)
	}
	if err := s.SetCertificateStatus(ctx, revokedID, model.CertificateRevoked, timePtr(time.Now().UTC())); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	counts, err := s.CertificateStatusCounts(ctx)
	if err != nil {
		t.Fatalf("CertificateStatusCounts: %v", err)
	}
	if counts[string(model.CertificateActive)] != 1 || counts[string(model.CertificateRevoked)] != 1 {
		t.Fatalf("counts = %v", counts)
	}
	if _, ok := counts[string(model.CertificateExpired)]; !ok {
		t.Fatalf("counts must include zero-valued statuses: %v", counts)
	}
}

func TestListExpiring(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if _, err := s.SaveCertificateVersion(ctx, certVersionInput("cert_0123456789abcdefghij", 1, "fp", []string{"example.com"})); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.ListExpiring(ctx, time.Now().UTC().Add(120*24*time.Hour))
	if err != nil {
		t.Fatalf("ListExpiring: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("ListExpiring = %+v", got)
	}
	got, err = s.ListExpiring(ctx, time.Now().UTC().Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("ListExpiring early: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListExpiring early = %+v", got)
	}
}

func TestDeleteVersionKeepsCurrent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	const certID = "cert_0123456789abcdefghij"
	if _, err := s.SaveCertificateVersion(ctx, certVersionInput(certID, 1, "fp1", []string{"example.com"})); err != nil {
		t.Fatalf("save v1: %v", err)
	}
	if _, err := s.SaveCertificateVersion(ctx, certVersionInput(certID, 2, "fp2", []string{"example.com"})); err != nil {
		t.Fatalf("save v2: %v", err)
	}
	versions, _ := s.ListVersions(ctx, certID)
	if err := s.DeleteVersion(ctx, versions[0].ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete current error = %v, want ErrConflict", err)
	}
	if err := s.DeleteVersion(ctx, versions[1].ID); err != nil {
		t.Fatalf("delete old: %v", err)
	}
	if err := s.DeleteVersion(ctx, versions[1].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing error = %v, want ErrNotFound", err)
	}
}

func seedAgent(t *testing.T, s *SQLiteStore) *model.Agent {
	t.Helper()
	a := &model.Agent{
		ID:                  "agt_1",
		Name:                "vps-1",
		SigningPublicKey:    "ed25519-pem",
		EncryptionPublicKey: "x25519-b64",
		Status:              model.AgentActive,
		Version:             "0.1.0",
		CreatedAt:           time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := s.CreateAgent(context.Background(), a); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	return a
}

func TestAgentGrantsAndEnrollToken(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	seedAgent(t, s)
	if err := s.CreateGrant(ctx, &model.AgentDomainGrant{
		AgentID: "agt_1", DomainPattern: "*.example.com", CreatedBy: "admin",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("CreateGrant: %v", err)
	}
	grants, err := s.ListGrants(ctx, "agt_1")
	if err != nil {
		t.Fatalf("ListGrants: %v", err)
	}
	if len(grants) != 1 || grants[0] != "*.example.com" {
		t.Fatalf("grants = %v", grants)
	}
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	hash := []byte("enroll-hash")
	if err := s.CreateToken(ctx, &model.AgentToken{
		ID: "tok_1", AgentID: "agt_1", Kind: model.TokenEnroll, FamilyID: "fam_1",
		TokenHash: hash, ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}); err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	agent, err := s.UseEnrollToken(ctx, hash, "vps-1", now)
	if err != nil {
		t.Fatalf("UseEnrollToken: %v", err)
	}
	if agent.ID != "agt_1" {
		t.Fatalf("agent = %+v", agent)
	}
	if _, err := s.UseEnrollToken(ctx, hash, "", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reuse error = %v, want ErrNotFound", err)
	}
	if _, err := s.UseEnrollToken(ctx, []byte("unknown"), "", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown error = %v, want ErrNotFound", err)
	}
	expired := []byte("expired-hash")
	if err := s.CreateToken(ctx, &model.AgentToken{
		ID: "tok_exp", AgentID: "agt_1", Kind: model.TokenEnroll, FamilyID: "fam_exp",
		TokenHash: expired, ExpiresAt: now.Add(-time.Hour), CreatedAt: now.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatalf("CreateToken expired: %v", err)
	}
	if _, err := s.UseEnrollToken(ctx, expired, "", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired error = %v, want ErrNotFound", err)
	}
}

func TestUseEnrollTokenNameMismatchDoesNotConsume(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	seedAgent(t, s)
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	hash := []byte("enroll-name-hash")
	if err := s.CreateToken(ctx, &model.AgentToken{
		ID: "tok_name", AgentID: "agt_1", Kind: model.TokenEnroll, FamilyID: "fam_name",
		TokenHash: hash, ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}); err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if _, err := s.UseEnrollToken(ctx, hash, "not-the-agent", now); !errors.Is(err, ErrEnrollNameMismatch) {
		t.Fatalf("name mismatch error = %v, want ErrEnrollNameMismatch", err)
	}
	agent, err := s.UseEnrollToken(ctx, hash, "vps-1", now)
	if err != nil {
		t.Fatalf("token was consumed by the name mismatch: %v", err)
	}
	if agent.ID != "agt_1" {
		t.Fatalf("agent = %+v", agent)
	}
	if _, err := s.UseEnrollToken(ctx, hash, "vps-1", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reuse error = %v, want ErrNotFound", err)
	}
}

func TestRotateRefreshTokenAndReuseRevokes(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	seedAgent(t, s)
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	oldHash := []byte("refresh-old")
	newHash := []byte("refresh-new")
	if err := s.CreateToken(ctx, &model.AgentToken{
		ID: "tok_r1", AgentID: "agt_1", Kind: model.TokenRefresh, FamilyID: "fam_1",
		TokenHash: oldHash, ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now.Add(-24 * time.Hour),
	}); err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	agent, err := s.RotateRefreshToken(ctx, oldHash, newHash, now)
	if err != nil {
		t.Fatalf("RotateRefreshToken: %v", err)
	}
	if agent.ID != "agt_1" {
		t.Fatalf("agent = %+v", agent)
	}
	if _, err := s.RotateRefreshToken(ctx, oldHash, []byte("refresh-newer"), now.Add(time.Minute)); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrConflict) {
		t.Fatalf("old refresh reuse error = %v", err)
	}
	revoked, err := s.GetAgent(ctx, "agt_1")
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if revoked.Status != model.AgentRevoked {
		t.Fatalf("agent status = %q, want revoked after refresh reuse", revoked.Status)
	}
}

func TestRecordReportUpsert(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	seedAgent(t, s)
	const certID = "cert_0123456789abcdefghij"
	if _, err := s.SaveCertificateVersion(ctx, certVersionInput(certID, 1, "fp", []string{"example.com"})); err != nil {
		t.Fatalf("save cert: %v", err)
	}
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	r := &model.AgentReport{
		AgentID: "agt_1", CertificateID: certID, Version: 1, FingerprintSHA256: "fp",
		InstalledAt: now, LastSeenAt: now, ReloadStatus: "ok",
	}
	if err := s.RecordReport(ctx, r); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}
	r.Version = 2
	r.ReloadStatus = "failed"
	r.ReloadError = "boom"
	r.LastSeenAt = now.Add(time.Minute)
	if err := s.RecordReport(ctx, r); err != nil {
		t.Fatalf("RecordReport update: %v", err)
	}
	var version int
	var status, msg string
	if err := s.db.QueryRow(`SELECT version, reload_status, reload_error FROM agent_cert_reports WHERE agent_id=? AND certificate_id=?`, "agt_1", certID).Scan(&version, &status, &msg); err != nil {
		t.Fatalf("query report: %v", err)
	}
	if version != 2 || status != "failed" || msg != "boom" {
		t.Fatalf("report = %d %s %s", version, status, msg)
	}
}

func TestSnapshot(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	seedAccount(t, s)
	dest := filepath.Join(t.TempDir(), "snapshot.db")
	if err := s.Snapshot(ctx, dest); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("empty snapshot")
	}
	db, err := sql.Open("sqlite", dest)
	if err != nil {
		t.Fatalf("open snapshot: %v", err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM acme_accounts`).Scan(&count); err != nil {
		t.Fatalf("query snapshot: %v", err)
	}
	if count != 1 {
		t.Fatalf("snapshot accounts = %d, want 1", count)
	}
	if err := s.Snapshot(ctx, dest); err == nil {
		t.Fatal("expected error snapshotting onto existing file")
	}
}

func timePtr(t time.Time) *time.Time { return &t }

func TestListCertificateExpiryProjection(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	const certID = "cert_0123456789abcdefghij"
	input := certVersionInput(certID, 2, "fp-expiry", []string{"expiry.example.com"})
	input.Certificate.PrimaryDomain = "expiry.example.com"
	input.Certificate.NotAfter = time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	if _, err := s.SaveCertificateVersion(ctx, input); err != nil {
		t.Fatalf("save certificate: %v", err)
	}

	rows, err := s.ListCertificateExpiry(ctx)
	if err != nil {
		t.Fatalf("ListCertificateExpiry: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	got := rows[0]
	if got.ID != certID || got.PrimaryDomain != "expiry.example.com" {
		t.Fatalf("identity = %s/%s", got.ID, got.PrimaryDomain)
	}
	if !got.NotAfter.Equal(input.Certificate.NotAfter) {
		t.Fatalf("not_after = %s, want %s", got.NotAfter, input.Certificate.NotAfter)
	}
	if got.Status != model.CertificateActive || got.CurrentVersion != 2 || got.FingerprintSHA256 != "fp-expiry" {
		t.Fatalf("projection = %+v", got)
	}
}
