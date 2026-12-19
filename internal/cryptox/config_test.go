package cryptox

import (
	"bytes"
	"strings"
	"testing"
)

func TestEncryptDecryptConfigRoundTripAndAAD(t *testing.T) {
	key := testMasterKey(t)
	plaintext := []byte(`{"name":"cf","kind":"cloudflare","api_token":"super-secret"}`)
	envelope, err := key.EncryptConfig("cf", "cloudflare", plaintext)
	if err != nil {
		t.Fatalf("EncryptConfig: %v", err)
	}
	if !strings.HasPrefix(string(envelope), ConfigEnvelopeFormat+"."+key.ID+".") {
		t.Fatalf("envelope = %q, want %s.%s prefix", envelope, ConfigEnvelopeFormat, key.ID)
	}
	if strings.Contains(string(envelope), "super-secret") || strings.Contains(string(envelope), "api_token") {
		t.Fatalf("encrypted envelope leaks plaintext: %q", envelope)
	}
	got, err := key.DecryptConfig("cf", "cloudflare", envelope)
	if err != nil {
		t.Fatalf("DecryptConfig: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("round trip = %q, want %q", got, plaintext)
	}
	if _, err := key.DecryptConfig("other", "cloudflare", envelope); err == nil {
		t.Fatal("renamed provider opened the config envelope")
	}
	if _, err := key.DecryptConfig("cf", "rfc2136", envelope); err == nil {
		t.Fatal("changed provider kind opened the config envelope")
	}

	other := testMasterKey(t)
	other.ID = key.ID
	if _, err := other.DecryptConfig("cf", "cloudflare", envelope); err == nil {
		t.Fatal("different master key material opened the config envelope")
	}

	tampered := append([]byte(nil), envelope...)
	tampered[len(tampered)-3] ^= 0x01
	if _, err := key.DecryptConfig("cf", "cloudflare", tampered); err == nil {
		t.Fatal("tampered config envelope was accepted")
	}
	if _, err := key.DecryptConfig("cf", "cloudflare", []byte("not-an-envelope")); err == nil {
		t.Fatal("malformed config envelope was accepted")
	}
	if _, err := key.EncryptConfig("", "cloudflare", plaintext); err == nil {
		t.Fatal("empty provider name was accepted")
	}
	if _, err := key.EncryptConfig("cf", "", plaintext); err == nil {
		t.Fatal("empty provider kind was accepted")
	}
	if _, err := key.EncryptConfig("cf", "cloudflare", nil); err == nil {
		t.Fatal("empty config plaintext was accepted")
	}
}
