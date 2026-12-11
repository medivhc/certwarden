package cryptox

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/nacl/box"

	"github.com/medivhc/certwarden/pkg/protocol"
)

func testMasterKey(t *testing.T) *MasterKey {
	t.Helper()
	var raw [MasterKeySize]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return &MasterKey{ID: "v1", Key: raw}
}

func TestParseMasterKey(t *testing.T) {
	raw := bytes.Repeat([]byte{0x42}, MasterKeySize)
	encoded := base64.StdEncoding.EncodeToString(raw)
	key, err := ParseMasterKey("v2", encoded)
	if err != nil {
		t.Fatalf("ParseMasterKey: %v", err)
	}
	if key.ID != "v2" {
		t.Fatalf("ID = %q, want v2", key.ID)
	}
	if !bytes.Equal(key.Key[:], raw) {
		t.Fatalf("key bytes differ")
	}
	for _, tc := range []struct {
		name string
		id   string
		in   string
	}{
		{"bad base64", "v1", "!!!"},
		{"short key", "v1", base64.StdEncoding.EncodeToString([]byte("short"))},
		{"empty id", "", encoded},
	} {
		if _, err := ParseMasterKey(tc.id, tc.in); err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
	}
}

func TestLoadMasterKey(t *testing.T) {
	raw := bytes.Repeat([]byte{0x17}, MasterKeySize)
	dir := t.TempDir()

	rawPath := filepath.Join(dir, "master.key")
	if err := os.WriteFile(rawPath, raw, 0o600); err != nil {
		t.Fatalf("write raw: %v", err)
	}
	key, err := LoadMasterKey(rawPath)
	if err != nil {
		t.Fatalf("LoadMasterKey raw: %v", err)
	}
	if !bytes.Equal(key.Key[:], raw) {
		t.Fatalf("raw key mismatch")
	}

	b64Path := filepath.Join(dir, "master.b64")
	if err := os.WriteFile(b64Path, []byte(base64.StdEncoding.EncodeToString(raw)+"\n"), 0o600); err != nil {
		t.Fatalf("write b64: %v", err)
	}
	key, err = LoadMasterKey(b64Path)
	if err != nil {
		t.Fatalf("LoadMasterKey b64: %v", err)
	}
	if !bytes.Equal(key.Key[:], raw) {
		t.Fatalf("b64 key mismatch")
	}

	if err := os.WriteFile(filepath.Join(dir, "short"), []byte("short"), 0o600); err != nil {
		t.Fatalf("write short: %v", err)
	}
	if _, err := LoadMasterKey(filepath.Join(dir, "short")); err == nil {
		t.Fatal("expected error for short key")
	}
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	m := testMasterKey(t)
	plaintext := []byte("-----BEGIN PRIVATE KEY-----\nsecret\n-----END PRIVATE KEY-----\n")
	env, err := m.Encrypt("cert_0123456789abcdefghij", 3, plaintext)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !strings.HasPrefix(string(env), "CW1.v1.") {
		t.Fatalf("envelope = %q, want CW1.v1. prefix", env)
	}
	got, err := m.Decrypt("cert_0123456789abcdefghij", 3, env)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("roundtrip mismatch")
	}
	if _, err := m.Decrypt("cert_other0123456789abc", 3, env); err == nil {
		t.Fatal("expected AAD cert id mismatch error")
	}
	if _, err := m.Decrypt("cert_0123456789abcdefghij", 4, env); err == nil {
		t.Fatal("expected AAD version mismatch error")
	}

	tampered := append([]byte(nil), env...)
	tampered[len(tampered)-2] ^= 0x01
	if _, err := m.Decrypt("cert_0123456789abcdefghij", 3, tampered); err == nil {
		t.Fatal("expected tamper detection")
	}
}

func TestEncryptRejectsBadInput(t *testing.T) {
	m := testMasterKey(t)
	if _, err := m.Encrypt("", 1, []byte("x")); err == nil {
		t.Fatal("expected error for empty cert id")
	}
	if _, err := m.Encrypt("cert", 0, []byte("x")); err == nil {
		t.Fatal("expected error for zero version")
	}
}

func TestEncryptUsesFreshNonce(t *testing.T) {
	m := testMasterKey(t)
	a, err := m.Encrypt("cert_0123456789abcdefghij", 1, []byte("same"))
	if err != nil {
		t.Fatalf("Encrypt a: %v", err)
	}
	b, err := m.Encrypt("cert_0123456789abcdefghij", 1, []byte("same"))
	if err != nil {
		t.Fatalf("Encrypt b: %v", err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("two encryptions produced identical envelopes; nonce is not fresh")
	}
}

func TestSealOpenPrivateKey(t *testing.T) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate box key: %v", err)
	}
	plaintext := []byte("private-key-pem")
	sealed, err := SealPrivateKey(*pub, plaintext)
	if err != nil {
		t.Fatalf("SealPrivateKey: %v", err)
	}
	got, err := OpenPrivateKey(*priv, sealed)
	if err != nil {
		t.Fatalf("OpenPrivateKey: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("open mismatch")
	}

	otherPub, otherPriv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate other key: %v", err)
	}
	_ = otherPub
	if _, err := OpenPrivateKey(*otherPriv, sealed); err == nil {
		t.Fatal("expected wrong-recipient error")
	}
	if _, err := OpenPrivateKey(*priv, sealed[:len(sealed)-1]); err == nil {
		t.Fatal("expected truncated ciphertext error")
	}
}

func sampleBundle() *protocol.Bundle {
	return &protocol.Bundle{
		Schema:            protocol.BundleSchema,
		CertificateID:     "cert_0123456789abcdefghij",
		Version:           2,
		PrimaryDomain:     "example.com",
		Names:             []string{"example.com", "*.example.com"},
		Issuer:            "Test CA",
		Serial:            "01",
		NotBefore:         time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		NotAfter:          time.Date(2026, 4, 2, 3, 4, 5, 0, time.UTC),
		FingerprintSHA256: "abc",
		ChainPEM:          "chain",
		FullchainPEM:      "fullchain",
		SealedPrivateKey:  "sealed",
		SealedKeyAlg:      protocol.SealedKeyAlg,
	}
}

func TestBundleDigest(t *testing.T) {
	b := sampleBundle()
	d1, err := BundleDigest(b)
	if err != nil {
		t.Fatalf("BundleDigest: %v", err)
	}
	d2, err := BundleDigest(b)
	if err != nil {
		t.Fatalf("BundleDigest second: %v", err)
	}
	if d1 != d2 {
		t.Fatalf("digest not stable: %q vs %q", d1, d2)
	}
	if !strings.HasPrefix(d1, "sha256:") || len(strings.TrimPrefix(d1, "sha256:")) != 64 {
		t.Fatalf("digest = %q, want sha256:<64 hex>", d1)
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(d1, "sha256:")); err != nil {
		t.Fatalf("digest hex: %v", err)
	}

	// DigestSHA256 itself is excluded from the canonical payload.
	b.DigestSHA256 = "whatever"
	d3, err := BundleDigest(b)
	if err != nil {
		t.Fatalf("BundleDigest with digest: %v", err)
	}
	if d3 != d1 {
		t.Fatalf("digest included DigestSHA256: %q vs %q", d1, d3)
	}

	b.Names = []string{"example.com"}
	d4, err := BundleDigest(b)
	if err != nil {
		t.Fatalf("BundleDigest changed: %v", err)
	}
	if d4 == d1 {
		t.Fatal("digest did not change when a field changed")
	}
}

func TestGenerateAndLoadSigningKey(t *testing.T) {
	key, err := GenerateSigningKey()
	if err != nil {
		t.Fatalf("GenerateSigningKey: %v", err)
	}
	if len(key.Private) == 0 || len(key.Public) == 0 || key.KID == "" {
		t.Fatalf("incomplete signing key: %+v", key)
	}
	encoded, err := MarshalSigningKey(key)
	if err != nil {
		t.Fatalf("MarshalSigningKey: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, key.KID+".key")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	loaded, err := LoadSigningKey(path)
	if err != nil {
		t.Fatalf("LoadSigningKey: %v", err)
	}
	if loaded.KID != key.KID {
		t.Fatalf("KID = %q, want %q", loaded.KID, key.KID)
	}
	if !bytes.Equal(loaded.Private, key.Private) || !bytes.Equal(loaded.Public, key.Public) {
		t.Fatal("loaded signing key differs")
	}
	if _, err := LoadSigningKey(filepath.Join(dir, "missing.key")); err == nil {
		t.Fatal("expected error for missing key")
	}
}
