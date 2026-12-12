package recovery

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/backup"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type backupFixture struct {
	archive  string
	master   *cryptox.MasterKey
	dataDir  string
	certID   string
	notAfter time.Time
}

func newBackupFixture(t *testing.T) *backupFixture {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.Open(filepath.Join(dataDir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	master := &cryptox.MasterKey{ID: "test"}
	master.Key[0] = 1
	repo := certrepo.NewService(st, master, dataDir)
	notAfter := time.Now().UTC().Add(90 * 24 * time.Hour)
	result, err := selfSignedIssueResult(t, []string{"example.com", "www.example.com"}, notAfter)
	if err != nil {
		t.Fatalf("selfSignedIssueResult: %v", err)
	}
	cert, err := repo.SaveIssued(context.Background(), result, certrepo.IssueMeta{
		PrimaryDomain: "example.com",
		Names:         []string{"example.com", "www.example.com"},
		KeyType:       protocol.KeyTypeECDSAP256,
	})
	if err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}

	signing, err := cryptox.GenerateSigningKey()
	if err != nil {
		t.Fatalf("GenerateSigningKey: %v", err)
	}
	signingPEM, err := cryptox.MarshalSigningKey(signing)
	if err != nil {
		t.Fatalf("MarshalSigningKey: %v", err)
	}
	signingDir := filepath.Join(dataDir, "token-signing")
	if err := os.MkdirAll(signingDir, 0o700); err != nil {
		t.Fatalf("mkdir signing: %v", err)
	}
	if err := os.WriteFile(filepath.Join(signingDir, signing.KID+".key"), signingPEM, 0o600); err != nil {
		t.Fatalf("write signing key: %v", err)
	}
	acmeDir := filepath.Join(dataDir, "acme", "letsencrypt", "acct_1")
	if err := os.MkdirAll(acmeDir, 0o700); err != nil {
		t.Fatalf("mkdir acme: %v", err)
	}
	if err := os.WriteFile(filepath.Join(acmeDir, "key.pem.enc"), []byte("account-key"), 0o600); err != nil {
		t.Fatalf("write account key: %v", err)
	}

	archive := filepath.Join(t.TempDir(), "certwarden-backup.tar.gz")
	if _, err := backup.Create(context.Background(), st, dataDir, archive); err != nil {
		t.Fatalf("backup.Create: %v", err)
	}
	return &backupFixture{archive: archive, master: master, dataDir: dataDir, certID: cert.ID, notAfter: notAfter}
}

func selfSignedIssueResult(t *testing.T, names []string, notAfter time.Time) (*acme.IssueResult, error) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              notAfter.UTC(),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return &acme.IssueResult{
		CertPEM:       certPEM,
		FullchainPEM:  certPEM,
		PrivateKeyPEM: keyPEM,
		Serial:        serial.Text(16),
		NotBefore:     template.NotBefore,
		NotAfter:      template.NotAfter,
	}, nil
}

func TestRestoreAndVerifyUsableCertificate(t *testing.T) {
	f := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "restored")
	result, err := Restore(context.Background(), f.archive, target, RestoreOptions{})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if result.Manifest == nil || result.Manifest.DataDir != f.dataDir {
		t.Fatalf("manifest data_dir = %+v, want %s", result.Manifest, f.dataDir)
	}
	if result.DatabasePath != filepath.Join(target, DatabaseName) {
		t.Fatalf("database path = %s", result.DatabasePath)
	}
	if _, err := os.Stat(filepath.Join(target, DatabaseName)); err != nil {
		t.Fatalf("restored database: %v", err)
	}

	report, err := Verify(context.Background(), target, VerifyOptions{MasterKey: f.master})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !report.OK {
		t.Fatalf("report not ok: %+v", report)
	}
	if len(report.Certificates) != 1 {
		t.Fatalf("certificates = %d", len(report.Certificates))
	}
	got := report.Certificates[0]
	if got.ID != f.certID || got.Version != 1 || got.Status != "ok" {
		t.Fatalf("certificate result = %+v", got)
	}
	if report.SigningKeys != 1 {
		t.Fatalf("signing keys = %d, want 1", report.SigningKeys)
	}

	// Prove that the restored repository can decrypt and seal the private key
	// through the production code path.
	restoredStore, err := store.Open(filepath.Join(target, DatabaseName))
	if err != nil {
		t.Fatalf("open restored store: %v", err)
	}
	defer restoredStore.Close()
	version, err := restoredStore.GetCurrentVersion(context.Background(), f.certID)
	if err != nil {
		t.Fatalf("GetCurrentVersion: %v", err)
	}
	if !strings.HasPrefix(version.CertPEMPath, target+string(filepath.Separator)) {
		t.Fatalf("path was not rewritten: %s", version.CertPEMPath)
	}
	repo := certrepo.NewService(restoredStore, f.master, target)
	var recipient [32]byte
	if _, err := rand.Read(recipient[:]); err != nil {
		t.Fatalf("recipient: %v", err)
	}
	bundle, err := repo.BuildBundle(context.Background(), f.certID, recipient)
	if err != nil {
		t.Fatalf("BuildBundle after restore: %v", err)
	}
	if bundle.CertificateID != f.certID || bundle.FingerprintSHA256 == "" || bundle.SealedPrivateKey == "" {
		t.Fatalf("bundle = %+v", bundle)
	}
}

func TestVerifyRejectsExpiredCertificateUnlessAllowed(t *testing.T) {
	f := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(context.Background(), f.archive, target, RestoreOptions{}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	afterExpiry := f.notAfter.Add(time.Hour)
	report, err := Verify(context.Background(), target, VerifyOptions{
		MasterKey: f.master,
		Now:       func() time.Time { return afterExpiry },
	})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if report.OK {
		t.Fatal("expired certificate passed a strict drill")
	}
	if report.Certificates[0].Status != "failed" {
		t.Fatalf("certificate status = %s", report.Certificates[0].Status)
	}
	report, err = Verify(context.Background(), target, VerifyOptions{
		MasterKey:    f.master,
		AllowExpired: true,
		Now:          func() time.Time { return afterExpiry },
	})
	if err != nil {
		t.Fatalf("Verify allow expired: %v", err)
	}
	if !report.OK || report.Certificates[0].Status != "warning" {
		t.Fatalf("allow-expired report = %+v", report)
	}
}

func TestVerifyRequiresMasterKey(t *testing.T) {
	f := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(context.Background(), f.archive, target, RestoreOptions{}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	report, err := Verify(context.Background(), target, VerifyOptions{})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if report.OK {
		t.Fatal("missing master key passed a full drill")
	}
	report, err = Verify(context.Background(), target, VerifyOptions{AllowMissingMasterKey: true})
	if err != nil {
		t.Fatalf("Verify partial: %v", err)
	}
	if !report.OK || len(report.Certificates[0].Warnings) == 0 {
		t.Fatalf("partial report = %+v", report)
	}
}

func TestVerifyRejectsWrongMasterKey(t *testing.T) {
	f := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(context.Background(), f.archive, target, RestoreOptions{}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	wrong := &cryptox.MasterKey{ID: "test"}
	wrong.Key[0] = 2
	report, err := Verify(context.Background(), target, VerifyOptions{MasterKey: wrong})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if report.OK {
		t.Fatal("wrong master key passed verification")
	}
	if len(report.Errors) == 0 {
		t.Fatal("wrong master key produced no errors")
	}
}

func TestRestoreRequiresForceToOverwrite(t *testing.T) {
	f := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(context.Background(), f.archive, target, RestoreOptions{}); err != nil {
		t.Fatalf("first Restore: %v", err)
	}
	if _, err := Restore(context.Background(), f.archive, target, RestoreOptions{}); err == nil {
		t.Fatal("second Restore overwrote an existing database without force")
	}
	if _, err := Restore(context.Background(), f.archive, target, RestoreOptions{Force: true}); err != nil {
		t.Fatalf("forced Restore: %v", err)
	}
}

func TestRestoreForceKeepsLocalMasterKey(t *testing.T) {
	f := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "restored")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	masterKeyPath := filepath.Join(target, "master.key")
	if err := os.WriteFile(masterKeyPath, []byte("local master key"), 0o600); err != nil {
		t.Fatalf("write master key: %v", err)
	}
	oldDB := filepath.Join(target, DatabaseName)
	if err := os.WriteFile(oldDB, []byte("old database"), 0o600); err != nil {
		t.Fatalf("write old database: %v", err)
	}
	if _, err := Restore(context.Background(), f.archive, target, RestoreOptions{Force: true}); err != nil {
		t.Fatalf("Restore into non-empty data dir: %v", err)
	}
	if raw, err := os.ReadFile(masterKeyPath); err != nil || string(raw) != "local master key" {
		t.Fatalf("local master key was not preserved: %q, %v", raw, err)
	}
	backups, err := filepath.Glob(oldDB + ".pre-restore-*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("previous database backup = %v, %v", backups, err)
	}
	if raw, err := os.ReadFile(backups[0]); err != nil || string(raw) != "old database" {
		t.Fatalf("previous database was not preserved: %q, %v", raw, err)
	}
	report, err := Verify(context.Background(), target, VerifyOptions{MasterKey: f.master})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !report.OK {
		t.Fatalf("report not ok: %+v", report)
	}
}

func TestExtractRejectsPathTraversalAndBadManifest(t *testing.T) {
	dir := t.TempDir()
	traversal := filepath.Join(dir, "traversal.tar.gz")
	writeTestArchive(t, traversal, []testEntry{{name: "../escape", body: "boom"}})
	if _, err := Extract(context.Background(), traversal, filepath.Join(dir, "out"), ExtractOptions{}); err == nil {
		t.Fatal("Extract accepted a traversal entry")
	}

	bad := filepath.Join(dir, "bad-checksum.tar.gz")
	manifest := backup.Manifest{
		Format:        backup.Format,
		CreatedAt:     time.Now().UTC(),
		SchemaVersion: 1,
		Files:         map[string]string{"snapshot.db": strings.Repeat("0", 64)},
	}
	raw, _ := json.Marshal(manifest)
	writeTestArchive(t, bad, []testEntry{
		{name: "snapshot.db", body: "not a database"},
		{name: ManifestName, body: string(raw)},
	})
	if _, err := Extract(context.Background(), bad, filepath.Join(dir, "bad-out"), ExtractOptions{}); err == nil {
		t.Fatal("Extract accepted a bad checksum")
	}
}

func TestRestoreForcePreservesDatabaseOnCorruptArchive(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	live := filepath.Join(target, DatabaseName)
	if err := os.WriteFile(live, []byte("last known good"), 0o600); err != nil {
		t.Fatalf("write database: %v", err)
	}
	bad := filepath.Join(dir, "bad.tar.gz")
	manifest := backup.Manifest{
		Format:        backup.Format,
		CreatedAt:     time.Now().UTC(),
		SchemaVersion: 1,
		Files:         map[string]string{"snapshot.db": strings.Repeat("0", 64)},
	}
	raw, _ := json.Marshal(manifest)
	writeTestArchive(t, bad, []testEntry{
		{name: "snapshot.db", body: "corrupt"},
		{name: ManifestName, body: string(raw)},
	})
	if _, err := Restore(context.Background(), bad, target, RestoreOptions{Force: true}); err == nil {
		t.Fatal("Restore accepted a corrupt archive")
	}
	if got, err := os.ReadFile(live); err != nil || string(got) != "last known good" {
		t.Fatalf("live database was destroyed: %q, %v", got, err)
	}
}

func TestExtractRejectsSymlinkTraversal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink creation, which unprivileged Windows users cannot rely on")
	}
	dir := t.TempDir()
	dest := filepath.Join(dir, "dest")
	if err := os.MkdirAll(dest, 0o700); err != nil {
		t.Fatalf("mkdir dest: %v", err)
	}
	outside := filepath.Join(dir, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dest, "certs")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	body := "escaped"
	manifest := backup.Manifest{
		Format:        backup.Format,
		CreatedAt:     time.Now().UTC(),
		SchemaVersion: 1,
		Files:         map[string]string{"certs/evil": sha256Hex(body)},
	}
	raw, _ := json.Marshal(manifest)
	archive := filepath.Join(dir, "symlink.tar.gz")
	writeTestArchive(t, archive, []testEntry{
		{name: "certs/evil", body: body},
		{name: ManifestName, body: string(raw)},
	})
	if _, err := Extract(context.Background(), archive, dest, ExtractOptions{AllowNonEmpty: true}); err == nil {
		t.Fatal("Extract wrote through a pre-existing symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "evil")); !os.IsNotExist(err) {
		t.Fatalf("file escaped the destination: %v", err)
	}
}

func sha256Hex(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

type testEntry struct {
	name string
	body string
}

func writeTestArchive(t *testing.T, path string, entries []testEntry) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create archive: %v", err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		hdr := &tar.Header{Name: entry.name, Mode: 0o600, Size: int64(len(entry.body)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write header: %v", err)
		}
		if _, err := tw.Write([]byte(entry.body)); err != nil {
			t.Fatalf("write body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close file: %v", err)
	}
}
