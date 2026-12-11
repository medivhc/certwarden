package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// TestRestoreDrillCLIProvesServiceUsability exercises the exact command
// contract used by deploy/scripts/certwarden-restore-drill.sh: create a backup,
// restore it into a scratch directory, verify certificate state, and then use
// the production repository path to build an agent bundle from the restored
// data.
func TestRestoreDrillCLIProvesServiceUsability(t *testing.T) {
	source := t.TempDir()
	dbPath := filepath.Join(source, "certwarden.db")
	if err := runMigrate([]string{"--data-dir", source, "--db", dbPath}); err != nil {
		t.Fatalf("runMigrate: %v", err)
	}

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	master := &cryptox.MasterKey{ID: cryptox.DefaultMasterKeyID}
	master.Key[0] = 1
	keyPath := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(keyPath, master.Key[:], 0o600); err != nil {
		t.Fatalf("write master key: %v", err)
	}
	repo := certrepo.NewService(st, master, source)
	result := selfSignedResult(t, []string{"drill.example", "www.drill.example"})
	cert, err := repo.SaveIssued(context.Background(), result, certrepo.IssueMeta{
		PrimaryDomain: "drill.example",
		Names:         []string{"drill.example", "www.drill.example"},
		KeyType:       protocol.KeyTypeECDSAP256,
	})
	if err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}

	archive := filepath.Join(t.TempDir(), "certwarden-backup.tar.gz")
	if err := runBackup([]string{"--data-dir", source, "--db", dbPath, "--out", archive}); err != nil {
		t.Fatalf("runBackup: %v", err)
	}

	restored := filepath.Join(t.TempDir(), "restored")
	if err := runRestoreDrill([]string{
		"--backup", archive,
		"--work-dir", restored,
		"--master-key", keyPath,
		"--json",
	}); err != nil {
		t.Fatalf("runRestoreDrill: %v", err)
	}
	if _, err := os.Stat(filepath.Join(restored, "certwarden.db")); err != nil {
		t.Fatalf("restored database missing: %v", err)
	}

	restoredStore, err := store.Open(filepath.Join(restored, "certwarden.db"))
	if err != nil {
		t.Fatalf("open restored store: %v", err)
	}
	defer restoredStore.Close()
	restoredRepo := certrepo.NewService(restoredStore, master, restored)
	var recipient [32]byte
	if _, err := rand.Read(recipient[:]); err != nil {
		t.Fatalf("recipient: %v", err)
	}
	bundle, err := restoredRepo.BuildBundle(context.Background(), cert.ID, recipient)
	if err != nil {
		t.Fatalf("BuildBundle from restored state: %v", err)
	}
	if bundle.CertificateID != cert.ID || bundle.FingerprintSHA256 == "" || bundle.SealedPrivateKey == "" {
		t.Fatalf("restored bundle = %+v", bundle)
	}
}

func selfSignedResult(t *testing.T, names []string) *acme.IssueResult {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(90 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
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
	}
}
