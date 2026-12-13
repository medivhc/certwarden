package certutil

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"testing"
	"time"
)

// TestValidateLeafRejectsUnknownEKUAndMalformedEd25519 closes the two profile
// branches that the p51 table-driven test did not reach: an unrecognised EKU
// OID (which crypto/x509 records in UnknownExtKeyUsage) and an Ed25519 key of
// the wrong length. Both must fail closed before a certificate is stored or
// installed.
func TestValidateLeafRejectsUnknownEKUAndMalformedEd25519(t *testing.T) {
	now := time.Now().UTC()

	t.Run("unknown EKU", func(t *testing.T) {
		leaf := auditLeaf(now)
		leaf.UnknownExtKeyUsage = []asn1.ObjectIdentifier{{1, 2, 3, 4}}
		if err := ValidateLeaf(leaf, now, 5*time.Minute); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unknown EKU error = %v, want ErrInvalid", err)
		}
	})

	t.Run("short Ed25519 key", func(t *testing.T) {
		leaf := auditLeaf(now)
		leaf.PublicKey = ed25519.PublicKey(make([]byte, ed25519.PublicKeySize-1))
		if err := ValidateLeaf(leaf, now, 5*time.Minute); !errors.Is(err, ErrInvalid) {
			t.Fatalf("short Ed25519 key error = %v, want ErrInvalid", err)
		}
	})
}

// TestValidateLeafProfileNilAndMatchPrivateKeyNonSigner covers the nil-profile
// guard and the crypto.Signer type assertion. A caller that passes a bare
// public value as a private key must get ErrInvalid rather than a panic.
func TestValidateLeafProfileNilAndMatchPrivateKeyNonSigner(t *testing.T) {
	if err := ValidateLeafProfile(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ValidateLeafProfile(nil) error = %v, want ErrInvalid", err)
	}

	now := time.Now().UTC()
	leaf := auditLeaf(now)
	for name, key := range map[string]any{
		"string": "not a key",
		"struct": struct{}{},
		"nil":    nil,
	} {
		t.Run(name, func(t *testing.T) {
			if err := MatchPrivateKey(key, leaf); !errors.Is(err, ErrInvalid) {
				t.Fatalf("MatchPrivateKey(%T) error = %v, want ErrInvalid", key, err)
			}
		})
	}
}

// TestValidateValidityRejectsZeroWindow covers the zero-value NotBefore/
// NotAfter guard. Parsed certificates always carry both, but synthetic
// certificates passed by callers may not.
func TestValidateValidityRejectsZeroWindow(t *testing.T) {
	now := time.Now().UTC()
	for name, leaf := range map[string]*x509.Certificate{
		"both zero":       {},
		"not before zero": {NotAfter: now.Add(time.Hour)},
		"not after zero":  {NotBefore: now.Add(-time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateValidity(leaf, now, 5*time.Minute); !errors.Is(err, ErrInvalid) {
				t.Fatalf("ValidateValidity error = %v, want ErrInvalid", err)
			}
		})
	}
}

// TestParsePrivateKeyAcceptsLegacyEncodings keeps the SEC1 and PKCS#1 fallbacks
// covered. The ACME client and agent may hand back either encoding depending on
// the account key type and issuer, so rejecting them would be a compatibility
// regression even though PKCS#8 is preferred.
func TestParsePrivateKeyAcceptsLegacyEncodings(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}
	pkcs1 := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)})
	if _, err := ParsePrivateKey(pkcs1); err != nil {
		t.Fatalf("ParsePrivateKey(PKCS#1): %v", err)
	}

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ec key: %v", err)
	}
	sec1DER, err := x509.MarshalECPrivateKey(ecKey)
	if err != nil {
		t.Fatalf("marshal EC key: %v", err)
	}
	sec1 := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: sec1DER})
	if _, err := ParsePrivateKey(sec1); err != nil {
		t.Fatalf("ParsePrivateKey(SEC1): %v", err)
	}
}

// TestParsePrivateKeyRejectsMalformedPEMBlock covers a block that pem.Decode
// cannot parse at all and a recognised block whose body is not a valid key.
func TestParsePrivateKeyRejectsMalformedPEMBlock(t *testing.T) {
	cases := map[string][]byte{
		"invalid base64": []byte("-----BEGIN PRIVATE KEY-----\nnot-base64!!!\n-----END PRIVATE KEY-----\n"),
		"empty body":     []byte("-----BEGIN PRIVATE KEY-----\n-----END PRIVATE KEY-----\n"),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParsePrivateKey(input); !errors.Is(err, ErrInvalid) {
				t.Fatalf("ParsePrivateKey error = %v, want ErrInvalid", err)
			}
		})
	}
}
