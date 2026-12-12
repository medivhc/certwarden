package certrepo

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"medivhc/tracekit"

	"golang.org/x/crypto/nacl/box"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type issuedFixture struct {
	result *acme.IssueResult
	keyPEM []byte
	leaf   *x509.Certificate
}

func makeIssued(t *testing.T, names []string, notBefore, notAfter time.Time) issuedFixture {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ca key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Root"},
		NotBefore:             notBefore.Add(-24 * time.Hour),
		NotAfter:              notAfter.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("ca cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse ca: %v", err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("leaf key: %v", err)
	}
	serial := big.NewInt(0x03ab)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("leaf cert: %v", err)
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	chainPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	fullchain := append(append([]byte(nil), certPEM...), chainPEM...)
	sum := sha256.Sum256(leaf.Raw)
	return issuedFixture{
		result: &acme.IssueResult{
			CertPEM:       certPEM,
			ChainPEM:      chainPEM,
			FullchainPEM:  fullchain,
			PrivateKeyPEM: append([]byte(nil), keyPEM...),
			Serial:        serial.Text(16),
			Fingerprint:   hex.EncodeToString(sum[:]),
			NotBefore:     notBefore,
			NotAfter:      notAfter,
		},
		keyPEM: keyPEM,
		leaf:   leaf,
	}
}

func newTestService(t *testing.T) (*Service, *store.SQLiteStore, *cryptox.MasterKey, string) {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.Open(filepath.Join(dataDir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var raw [cryptox.MasterKeySize]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("master key: %v", err)
	}
	master := &cryptox.MasterKey{ID: "v1", Key: raw}
	svc := NewService(st, master, dataDir)
	svc.now = func() time.Time { return time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC) }
	return svc, st, master, dataDir
}

func TestSaveIssuedWritesEncryptedVersion(t *testing.T) {
	ctx := context.Background()
	svc, st, master, dataDir := newTestService(t)
	now := svc.now()
	fix := makeIssued(t, []string{"example.com", "*.example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	meta := IssueMeta{PrimaryDomain: "example.com", Names: []string{"example.com", "*.example.com"}, KeyType: protocol.KeyTypeECDSAP256}

	cert, err := svc.SaveIssued(ctx, fix.result, meta)
	if err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}
	if !strings.HasPrefix(cert.ID, "cert_") || cert.CurrentVersion != 1 || cert.Status != model.CertificateActive {
		t.Fatalf("cert = %+v", cert)
	}
	for _, b := range fix.result.PrivateKeyPEM {
		if b != 0 {
			t.Fatal("SaveIssued did not zero the in-memory private key")
		}
	}
	if cert.FingerprintSHA256 != fix.result.Fingerprint {
		t.Fatalf("fingerprint = %q, want %q", cert.FingerprintSHA256, fix.result.Fingerprint)
	}
	versionDir := filepath.Join(dataDir, "certs", cert.ID, "1")
	for _, name := range []string{"cert.pem", "chain.pem", "fullchain.pem", "privkey.pem.enc", "meta.json"} {
		if _, err := os.Stat(filepath.Join(versionDir, name)); err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
	}
	gotCert, err := os.ReadFile(filepath.Join(versionDir, "cert.pem"))
	if err != nil {
		t.Fatalf("read cert: %v", err)
	}
	if !bytes.Equal(gotCert, fix.result.CertPEM) {
		t.Fatal("stored certificate differs from issued certificate")
	}
	enc, err := os.ReadFile(filepath.Join(versionDir, "privkey.pem.enc"))
	if err != nil {
		t.Fatalf("read encrypted key: %v", err)
	}
	if bytes.Contains(enc, []byte("PRIVATE KEY")) {
		t.Fatal("private key file contains plaintext PEM")
	}
	plain, err := master.Decrypt(cert.ID, 1, enc)
	if err != nil {
		t.Fatalf("decrypt key: %v", err)
	}
	if !bytes.Equal(plain, fix.keyPEM) {
		t.Fatal("decrypted key differs")
	}
	info, err := os.Stat(filepath.Join(versionDir, "privkey.pem.enc"))
	if err != nil {
		t.Fatalf("stat key: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode = %o, want 600", info.Mode().Perm())
	}

	cur, err := svc.CurrentVersion(ctx, cert.ID)
	if err != nil {
		t.Fatalf("CurrentVersion: %v", err)
	}
	if cur.Version != 1 || !cur.IsCurrent || cur.KeyWrap != "aes-256-gcm:v1" {
		t.Fatalf("current version = %+v", cur)
	}
	names, err := st.ListCertificateNames(ctx, cert.ID)
	if err != nil {
		t.Fatalf("names: %v", err)
	}
	if strings.Join(names, ",") != "*.example.com,example.com" {
		t.Fatalf("names = %v", names)
	}
}

func TestSaveIssuedRenewalKeepsOldVersion(t *testing.T) {
	ctx := context.Background()
	svc, st, _, dataDir := newTestService(t)
	now := svc.now()
	v1 := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	cert, err := svc.SaveIssued(ctx, v1.result, IssueMeta{PrimaryDomain: "example.com", Names: []string{"example.com"}, KeyType: protocol.KeyTypeECDSAP256})
	if err != nil {
		t.Fatalf("SaveIssued v1: %v", err)
	}
	oldPath := filepath.Join(dataDir, "certs", cert.ID, "1", "cert.pem")
	oldBytes, _ := os.ReadFile(oldPath)

	v2 := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(120*24*time.Hour))
	updated, err := svc.SaveIssued(ctx, v2.result, IssueMeta{
		CertificateID: cert.ID, PrimaryDomain: "example.com", Names: []string{"example.com"}, KeyType: protocol.KeyTypeECDSAP256,
	})
	if err != nil {
		t.Fatalf("SaveIssued v2: %v", err)
	}
	if updated.CurrentVersion != 2 || updated.FingerprintSHA256 != v2.result.Fingerprint {
		t.Fatalf("updated = %+v", updated)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "certs", cert.ID, "2", "cert.pem")); err != nil {
		t.Fatalf("v2 file missing: %v", err)
	}
	stillOld, _ := os.ReadFile(oldPath)
	if !bytes.Equal(oldBytes, stillOld) {
		t.Fatal("old version files were modified")
	}
	versions, err := st.ListVersions(ctx, cert.ID)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != 2 || versions[1].Version != 1 {
		t.Fatalf("versions = %+v", versions)
	}
}

func TestSaveIssuedValidation(t *testing.T) {
	ctx := context.Background()
	svc, st, _, _ := newTestService(t)
	now := svc.now()
	base := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	meta := IssueMeta{PrimaryDomain: "example.com", Names: []string{"example.com"}, KeyType: protocol.KeyTypeECDSAP256}

	tests := []struct {
		name   string
		mutate func(*acme.IssueResult) IssueMeta
	}{
		{"san mismatch", func(r *acme.IssueResult) IssueMeta {
			m := meta
			m.Names = []string{"other.example"}
			return m
		}},
		{"key mismatch", func(r *acme.IssueResult) IssueMeta {
			other := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
			r.PrivateKeyPEM = other.keyPEM
			return meta
		}},
		{"expired", func(r *acme.IssueResult) IssueMeta {
			exp := makeIssued(t, []string{"example.com"}, now.Add(-48*time.Hour), now.Add(-time.Hour))
			*r = *exp.result
			return meta
		}},
		{"missing key", func(r *acme.IssueResult) IssueMeta {
			r.PrivateKeyPEM = nil
			return meta
		}},
		{"key type mismatch", func(r *acme.IssueResult) IssueMeta {
			m := meta
			m.KeyType = protocol.KeyTypeRSA2048
			return m
		}},
		{"missing primary domain", func(r *acme.IssueResult) IssueMeta {
			m := meta
			m.PrimaryDomain = ""
			return m
		}},
		{"primary domain not in sans", func(r *acme.IssueResult) IssueMeta {
			m := meta
			m.PrimaryDomain = "other.example"
			return m
		}},
		{"bad cert id", func(r *acme.IssueResult) IssueMeta {
			m := meta
			m.CertificateID = "../../etc/passwd"
			return m
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := *base.result
			result.PrivateKeyPEM = append([]byte(nil), base.result.PrivateKeyPEM...)
			m := tc.mutate(&result)
			if _, err := svc.SaveIssued(ctx, &result, m); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
	if _, err := st.GetCertificate(ctx, "cert_0123456789abcdefghij"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unexpected certificate in store: %v", err)
	}
}

func TestSaveIssuedEmitsTraceEvents(t *testing.T) {
	traceDir := t.TempDir()
	rt, err := tracing.Init(tracing.Config{Dir: traceDir, FlushInterval: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("tracing.Init: %v", err)
	}
	defer rt.Close()

	ctx := context.Background()
	svc, _, _, _ := newTestService(t)
	now := svc.now()
	fix := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	meta := IssueMeta{PrimaryDomain: "example.com", Names: []string{"example.com"}, KeyType: protocol.KeyTypeECDSAP256}
	cert, err := svc.SaveIssued(ctx, fix.result, meta)
	if err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}
	if err := rt.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	events, err := tracekit.Query(tracekit.QueryFilter{Dir: traceDir, Event: "cert.save.*"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	var start, done bool
	for _, event := range events {
		if event.TraceID == 0 {
			t.Fatalf("event %s has no trace id", event.Name)
		}
		switch event.Name {
		case "cert.save.start":
			start = true
		case "cert.save.done":
			done = true
			if event.KV["cert_id"] != cert.ID || fmt.Sprint(event.KV["version"]) != "1" {
				t.Fatalf("done kv = %#v", event.KV)
			}
		}
	}
	if !start || !done {
		t.Fatalf("missing cert.save events: %+v", events)
	}
}

func TestGCKeepsCurrentAndRecent(t *testing.T) {
	ctx := context.Background()
	svc, st, _, dataDir := newTestService(t)
	now := svc.now()
	var certID string
	for i := 0; i < 4; i++ {
		fix := makeIssued(t, []string{"example.com"}, now.Add(-time.Hour), now.Add(time.Duration(90+i)*24*time.Hour))
		meta := IssueMeta{PrimaryDomain: "example.com", Names: []string{"example.com"}, KeyType: protocol.KeyTypeECDSAP256, CertificateID: certID}
		cert, err := svc.SaveIssued(ctx, fix.result, meta)
		if err != nil {
			t.Fatalf("SaveIssued %d: %v", i, err)
		}
		certID = cert.ID
	}
	if err := svc.GC(ctx, certID, 2); err != nil {
		t.Fatalf("GC: %v", err)
	}
	versions, err := st.ListVersions(ctx, certID)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != 4 || versions[1].Version != 3 {
		t.Fatalf("versions after GC = %+v", versions)
	}
	for _, v := range []int{1, 2} {
		if _, err := os.Stat(filepath.Join(dataDir, "certs", certID, strconv.Itoa(v))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("version %d dir still exists: %v", v, err)
		}
	}
	if err := svc.GC(ctx, certID, 0); err != nil {
		t.Fatalf("GC keep 0: %v", err)
	}
	versions, _ = st.ListVersions(ctx, certID)
	if len(versions) != 2 {
		t.Fatalf("GC with keep<2 removed too much: %+v", versions)
	}
	if versions[0].Version != 4 || !versions[0].IsCurrent {
		t.Fatalf("current version lost: %+v", versions)
	}
}

func TestBuildBundleSealsKeyForAgent(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newTestService(t)
	now := svc.now()
	fix := makeIssued(t, []string{"example.com", "*.example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	cert, err := svc.SaveIssued(ctx, fix.result, IssueMeta{PrimaryDomain: "example.com", Names: []string{"example.com", "*.example.com"}, KeyType: protocol.KeyTypeECDSAP256})
	if err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("box key: %v", err)
	}
	bundle, err := svc.BuildBundle(ctx, cert.ID, *pub)
	if err != nil {
		t.Fatalf("BuildBundle: %v", err)
	}
	if bundle.Schema != protocol.BundleSchema || bundle.CertificateID != cert.ID || bundle.Version != 1 {
		t.Fatalf("bundle meta = %+v", bundle)
	}
	if bundle.SealedKeyAlg != protocol.SealedKeyAlg || bundle.SealedPrivateKey == "" {
		t.Fatalf("sealed key fields = %+v", bundle)
	}
	sealed, err := base64.RawURLEncoding.DecodeString(bundle.SealedPrivateKey)
	if err != nil {
		t.Fatalf("decode sealed key: %v", err)
	}
	opened, err := cryptox.OpenPrivateKey(*priv, sealed)
	if err != nil {
		t.Fatalf("open sealed key: %v", err)
	}
	if !bytes.Equal(opened, fix.keyPEM) {
		t.Fatal("sealed key does not match issued key")
	}
	if !strings.Contains(bundle.FullchainPEM, "BEGIN CERTIFICATE") || !strings.Contains(bundle.ChainPEM, "BEGIN CERTIFICATE") {
		t.Fatalf("bundle chain incomplete: %+v", bundle)
	}
	digest, err := cryptox.BundleDigest(bundle)
	if err != nil {
		t.Fatalf("BundleDigest: %v", err)
	}
	if bundle.DigestSHA256 != digest {
		t.Fatalf("digest = %q, want %q", bundle.DigestSHA256, digest)
	}
	if _, err := cryptox.OpenPrivateKey(*priv, append(sealed[:len(sealed)-1], sealed[len(sealed)-1]^1)); err == nil {
		t.Fatal("tampered sealed key opened")
	}
}

func TestFindForNameDelegates(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newTestService(t)
	now := svc.now()
	fix := makeIssued(t, []string{"example.com", "*.example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	if _, err := svc.SaveIssued(ctx, fix.result, IssueMeta{PrimaryDomain: "example.com", Names: []string{"example.com", "*.example.com"}, KeyType: protocol.KeyTypeECDSAP256}); err != nil {
		t.Fatalf("SaveIssued: %v", err)
	}
	got, err := svc.FindForName(ctx, "www.example.com")
	if err != nil {
		t.Fatalf("FindForName: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("FindForName = %+v", got)
	}
	got, err = svc.FindForName(ctx, "a.b.example.com")
	if err != nil {
		t.Fatalf("FindForName deep: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("deep wildcard matched: %+v", got)
	}
}
