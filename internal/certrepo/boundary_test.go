package certrepo

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func TestValidateIssuedLifecycleBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	t.Run("expires exactly now", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(-time.Hour), now)
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate that expires at the validation instant")
		}
	})
	t.Run("one second of remaining life", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(-time.Hour), now.Add(time.Second))
		if _, _, err := validateIssued(fixture.result, names, now); err != nil {
			t.Fatalf("rejected a still-valid certificate: %v", err)
		}
	})
	t.Run("not before exactly within skew", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(nameValidationSkew), now.Add(24*time.Hour))
		if _, _, err := validateIssued(fixture.result, names, now); err != nil {
			t.Fatalf("rejected NotBefore at the skew boundary: %v", err)
		}
	})
	t.Run("not before beyond skew", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(nameValidationSkew+time.Second), now.Add(24*time.Hour))
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate that is not valid yet")
		}
	})
}

func TestValidateIssuedValidityWindowBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}

	t.Run("empty window", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(time.Minute), now.Add(time.Minute))
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate whose validity window is empty")
		}
	})
	t.Run("inverted window", func(t *testing.T) {
		fixture := makeIssued(t, names, now.Add(2*time.Minute), now.Add(time.Minute))
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate whose NotBefore is after NotAfter")
		}
	})
	t.Run("overlong window", func(t *testing.T) {
		notBefore := now.Add(-time.Hour)
		notAfter := notBefore.Add(certutil.MaxCertificateLifetime + time.Second)
		fixture := makeIssued(t, names, notBefore, notAfter)
		if _, _, err := validateIssued(fixture.result, names, now); err == nil {
			t.Fatal("accepted a certificate beyond the maximum lifetime")
		}
	})
	t.Run("maximum lifetime accepted", func(t *testing.T) {
		notBefore := now.Add(-time.Hour)
		notAfter := notBefore.Add(certutil.MaxCertificateLifetime)
		fixture := makeIssued(t, names, notBefore, notAfter)
		if _, _, err := validateIssued(fixture.result, names, now); err != nil {
			t.Fatalf("rejected the maximum accepted lifetime: %v", err)
		}
	})
	t.Run("zoned clock compares absolute time", func(t *testing.T) {
		zone := time.FixedZone("UTC+14", 14*60*60)
		valid := makeIssued(t, names, now.Add(-time.Hour), now.Add(time.Hour))
		if _, _, err := validateIssued(valid.result, names, now.In(zone)); err != nil {
			t.Fatalf("rejected a valid certificate under a zoned clock: %v", err)
		}
		expired := makeIssued(t, names, now.Add(-2*time.Hour), now)
		if _, _, err := validateIssued(expired.result, names, now.In(zone)); err == nil {
			t.Fatal("accepted an expired certificate under a zoned clock")
		}
	})
}

func TestValidateIssuedLeafProfileBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}
	validity := func(tmpl *x509.Certificate) {
		tmpl.NotBefore = now.Add(-time.Hour)
		tmpl.NotAfter = now.Add(24 * time.Hour)
		tmpl.DNSNames = append([]string(nil), names...)
		tmpl.BasicConstraintsValid = true
	}

	t.Run("CA leaf", func(t *testing.T) {
		tmpl := &x509.Certificate{
			IsCA:     true,
			KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		}
		validity(tmpl)
		result := selfSignedIssueResult(t, tmpl)
		if _, _, err := validateIssued(result, names, now); err == nil {
			t.Fatal("accepted a CA certificate as a leaf")
		}
	})
	t.Run("client-auth only", func(t *testing.T) {
		tmpl := &x509.Certificate{
			KeyUsage:    x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}
		validity(tmpl)
		result := selfSignedIssueResult(t, tmpl)
		if _, _, err := validateIssued(result, names, now); err == nil {
			t.Fatal("accepted a client-auth-only certificate as a server certificate")
		}
	})
	t.Run("no extended key usage", func(t *testing.T) {
		tmpl := &x509.Certificate{KeyUsage: x509.KeyUsageDigitalSignature}
		validity(tmpl)
		result := selfSignedIssueResult(t, tmpl)
		if _, _, err := validateIssued(result, names, now); err != nil {
			t.Fatalf("rejected a certificate without EKU: %v", err)
		}
	})
}

func TestValidateIssuedChainBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	names := []string{"example.com"}
	base := makeIssued(t, names, now.Add(-time.Hour), now.Add(24*time.Hour))
	other := makeIssued(t, names, now.Add(-time.Hour), now.Add(24*time.Hour))

	run := func(t *testing.T, chainPEM []byte) error {
		t.Helper()
		result := *base.result
		result.ChainPEM = append([]byte(nil), chainPEM...)
		// Let validateIssued rebuild the fullchain from certPEM + chainPEM so
		// this test isolates chain validation.
		result.FullchainPEM = nil
		_, _, err := validateIssued(&result, names, now)
		return err
	}

	t.Run("valid chain", func(t *testing.T) {
		if err := run(t, base.result.ChainPEM); err != nil {
			t.Fatalf("rejected a valid chain: %v", err)
		}
	})
	t.Run("unrelated trailing certificate", func(t *testing.T) {
		chain := append(append([]byte(nil), base.result.ChainPEM...), other.result.ChainPEM...)
		if err := run(t, chain); err == nil {
			t.Fatal("accepted a chain with an unrelated trailing certificate")
		}
	})
	t.Run("reversed chain", func(t *testing.T) {
		chain := append(append([]byte(nil), other.result.ChainPEM...), base.result.ChainPEM...)
		if err := run(t, chain); err == nil {
			t.Fatal("accepted a reversed chain")
		}
	})
	t.Run("overlong chain", func(t *testing.T) {
		var chain []byte
		for i := 0; i <= maxChainCertificates; i++ {
			chain = append(chain, base.result.ChainPEM...)
		}
		if err := run(t, chain); err == nil {
			t.Fatal("accepted a chain longer than the limit")
		}
	})
}

func TestSaveIssuedRejectsInconsistentFullchain(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newTestService(t)
	now := svc.now()
	names := []string{"example.com"}
	meta := IssueMeta{PrimaryDomain: "example.com", Names: names, KeyType: protocol.KeyTypeECDSAP256}
	base := makeIssued(t, names, now.Add(-time.Hour), now.Add(24*time.Hour))
	other := makeIssued(t, names, now.Add(-time.Hour), now.Add(24*time.Hour))

	t.Run("fullchain starts with another leaf", func(t *testing.T) {
		result := *base.result
		result.PrivateKeyPEM = append([]byte(nil), base.result.PrivateKeyPEM...)
		result.FullchainPEM = append([]byte(nil), other.result.FullchainPEM...)
		if _, err := svc.SaveIssued(ctx, &result, meta); err == nil {
			t.Fatal("accepted a fullchain belonging to a different leaf")
		}
	})
	t.Run("fullchain omits chain certificates", func(t *testing.T) {
		result := *base.result
		result.PrivateKeyPEM = append([]byte(nil), base.result.PrivateKeyPEM...)
		result.FullchainPEM = append([]byte(nil), base.result.CertPEM...)
		if _, err := svc.SaveIssued(ctx, &result, meta); err == nil {
			t.Fatal("accepted a fullchain that omits chain.pem certificates")
		}
	})
}

func TestValidateKeyTypeBoundaries(t *testing.T) {
	p256 := &ecdsa.PublicKey{Curve: elliptic.P256()}
	p384 := &ecdsa.PublicKey{Curve: elliptic.P384()}
	rsa2048 := &rsa.PublicKey{N: new(big.Int).Lsh(big.NewInt(1), 2047)}
	rsa3072 := &rsa.PublicKey{N: new(big.Int).Lsh(big.NewInt(1), 3071)}
	rsa4096 := &rsa.PublicKey{N: new(big.Int).Lsh(big.NewInt(1), 4095)}

	tests := []struct {
		name    string
		keyType protocol.KeyType
		public  any
		wantErr bool
	}{
		{"ecdsa-p256", protocol.KeyTypeECDSAP256, p256, false},
		{"ecdsa-p384 as p256", protocol.KeyTypeECDSAP256, p384, true},
		{"rsa-2048", protocol.KeyTypeRSA2048, rsa2048, false},
		{"rsa-3072 as rsa-2048", protocol.KeyTypeRSA2048, rsa3072, true},
		{"rsa-4096", protocol.KeyTypeRSA4096, rsa4096, false},
		{"rsa-2048 as rsa-4096", protocol.KeyTypeRSA4096, rsa2048, true},
		{"ecdsa as rsa", protocol.KeyTypeRSA2048, p256, true},
		{"unsupported key type", protocol.KeyType("ed25519"), p256, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateKeyType(tc.keyType, &x509.Certificate{PublicKey: tc.public})
			if tc.wantErr && err == nil {
				t.Fatal("expected an error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestCertificateIDPatternRejectsInjection(t *testing.T) {
	valid := "cert_" + "0123456789abcdefghij"
	if !certIDPattern.MatchString(valid) {
		t.Fatalf("pattern rejected a generated id %q", valid)
	}
	invalid := []string{
		"",
		"cert_../../etc/passwd",
		"cert_0123456789abcdefghij/../x",
		"cert_0123456789ABCDEFGHIJ",
		"cert_0123456789abcdefghij\n",
		"cert_short",
		"../cert_0123456789abcdefghij",
	}
	for _, id := range invalid {
		if certIDPattern.MatchString(id) {
			t.Fatalf("pattern accepted unsafe id %q", id)
		}
	}
}

func selfSignedIssueResult(t *testing.T, tmpl *x509.Certificate) *acme.IssueResult {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	if tmpl.SerialNumber == nil {
		tmpl.SerialNumber = big.NewInt(42)
	}
	if tmpl.Subject.CommonName == "" && len(tmpl.DNSNames) > 0 {
		tmpl.Subject = pkix.Name{CommonName: tmpl.DNSNames[0]}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create self-signed certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	return &acme.IssueResult{
		CertPEM:       pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		PrivateKeyPEM: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		NotBefore:     tmpl.NotBefore,
		NotAfter:      tmpl.NotAfter,
	}
}
