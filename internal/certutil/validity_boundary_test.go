package certutil

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"testing"
	"time"
)

func validityCert(t *testing.T, notBefore, notAfter time.Time) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "example.com"},
		DNSNames:     []string{"example.com"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestValidateValidityBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	skew := 5 * time.Minute
	maxNotAfter := now.Add(-time.Hour).Add(maxCertificateLifetime)

	tests := []struct {
		name      string
		notBefore time.Time
		notAfter  time.Time
		wantErr   bool
	}{
		{name: "valid", notBefore: now.Add(-time.Hour), notAfter: now.Add(90 * 24 * time.Hour)},
		{name: "expires exactly now", notBefore: now.Add(-time.Hour), notAfter: now, wantErr: true},
		{name: "not before exactly at skew", notBefore: now.Add(skew), notAfter: now.Add(24 * time.Hour)},
		{name: "not before beyond skew", notBefore: now.Add(skew + time.Second), notAfter: now.Add(24 * time.Hour), wantErr: true},
		{name: "inverted window", notBefore: now.Add(2 * time.Minute), notAfter: now.Add(time.Minute), wantErr: true},
		{name: "zero length window", notBefore: now.Add(time.Minute), notAfter: now.Add(time.Minute), wantErr: true},
		{name: "maximum lifetime", notBefore: now.Add(-time.Hour), notAfter: maxNotAfter},
		{name: "lifetime beyond maximum", notBefore: now.Add(-time.Hour), notAfter: maxNotAfter.Add(time.Second), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			leaf, err := ParseLeaf(validityCert(t, tc.notBefore, tc.notAfter))
			if err != nil {
				t.Fatalf("ParseLeaf: %v", err)
			}
			err = ValidateValidity(leaf, now, skew)
			if tc.wantErr && err == nil {
				t.Fatal("ValidateValidity accepted an invalid window")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateValidity = %v, want accepted", err)
			}
			if tc.wantErr && !errors.Is(err, ErrInvalid) {
				t.Fatalf("ValidateValidity error = %v, want ErrInvalid", err)
			}
		})
	}
	if err := ValidateValidity(nil, now, skew); err == nil {
		t.Fatal("ValidateValidity(nil) accepted a nil certificate")
	}
}

func TestParseInputSizeCaps(t *testing.T) {
	oversized := bytes.Repeat([]byte("A"), maxPEMInputSize+1)
	if _, err := ParseLeaf(oversized); err == nil {
		t.Fatal("ParseLeaf accepted an oversized input")
	}
	if _, err := ParseChain(oversized); err == nil {
		t.Fatal("ParseChain accepted an oversized input")
	}
	if _, err := ParsePrivateKey(oversized); err == nil {
		t.Fatal("ParsePrivateKey accepted an oversized input")
	}
}

// TestParseLeafRejectsLeafPlusChain documents that ParseLeaf is deliberately
// single-certificate; callers holding a fullchain must split it first. The
// agent installer previously relied on the old lenient behaviour and installed
// nothing once strict parsing landed.
func TestParseLeafRejectsLeafPlusChain(t *testing.T) {
	leafPEM := validityCert(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	fullchain := append(append([]byte(nil), leafPEM...), leafPEM...)
	if _, err := ParseLeaf(fullchain); err == nil {
		t.Fatal("ParseLeaf accepted a multi-certificate bundle")
	}
}
