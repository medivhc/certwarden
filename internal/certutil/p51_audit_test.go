package certutil

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

func auditLeaf(now time.Time) *x509.Certificate {
	return &x509.Certificate{
		SerialNumber: big.NewInt(42),
		DNSNames:     []string{"example.com", "*.example.com"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(90 * 24 * time.Hour),
		PublicKey:    &ecdsa.PublicKey{Curve: elliptic.P256()},
	}
}

func TestNormalizeNamesRejectsUnsafeInputsAudit(t *testing.T) {
	tooMany := make([]string, MaxNames+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("host%03d.example.com", i)
	}
	tests := []struct {
		name  string
		names []string
	}{
		{"empty entry", []string{""}},
		{"nul byte", []string{"exa\x00mple.com"}},
		{"control character", []string{"example.com\x01"}},
		{"embedded space", []string{"exa mple.com"}},
		{"path separator", []string{"example.com/../../etc"}},
		{"backslash", []string{`example.com\..\x`}},
		{"underscore", []string{"a_b.example.com"}},
		{"leading hyphen", []string{"-bad.example.com"}},
		{"trailing hyphen", []string{"bad-.example.com"}},
		{"label too long", []string{strings.Repeat("a", MaxLabelLength+1) + ".example.com"}},
		{"name too long", []string{strings.Repeat("a.", 130) + "com"}},
		{"ipv4 literal", []string{"10.0.0.1"}},
		{"ipv6 literal", []string{"::1"}},
		{"wildcard ip", []string{"*.10.0.0.1"}},
		{"bad wildcard", []string{"www.*.example.com"}},
		{"double dot", []string{"a..b"}},
		{"too many names", tooMany},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NormalizeNames(tc.names)
			if err == nil {
				t.Fatalf("NormalizeNames(%q) accepted unsafe input", tc.names)
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestNormalizeNamesBoundaryLimits(t *testing.T) {
	maxLabel := strings.Repeat("a", MaxLabelLength) + ".example.com"
	if _, err := NormalizeNames([]string{maxLabel}); err != nil {
		t.Fatalf("63-byte label rejected: %v", err)
	}
	maxNames := make([]string, MaxNames)
	for i := range maxNames {
		maxNames[i] = fmt.Sprintf("h%03d.example.com", i)
	}
	if _, err := NormalizeNames(maxNames); err != nil {
		t.Fatalf("%d names rejected: %v", MaxNames, err)
	}
	if _, err := NormalizeNames([]string{"*.Example.COM."}); err != nil {
		t.Fatalf("wildcard rejected: %v", err)
	}
}

func TestParseLeafRejectsTrailingData(t *testing.T) {
	_, certPEM, _ := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	if _, err := ParseLeaf(certPEM); err != nil {
		t.Fatalf("valid leaf rejected: %v", err)
	}
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"second certificate", append(append([]byte(nil), certPEM...), certPEM...)},
		{"garbage", append(append([]byte(nil), certPEM...), []byte("GARBAGE")...)},
		{"comment", append(append([]byte(nil), certPEM...), []byte("# not pem")...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseLeaf(tc.data); !errors.Is(err, ErrInvalid) {
				t.Fatalf("ParseLeaf error = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestParseChainRejectsOversizedOrTrailingData(t *testing.T) {
	_, certPEM, _ := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	if _, err := ParseChain(append(append([]byte(nil), certPEM...), []byte("GARBAGE")...)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("trailing garbage accepted: %v", err)
	}

	var many []byte
	for i := 0; i <= MaxChainCertificates; i++ {
		many = append(many, certPEM...)
	}
	if _, err := ParseChain(many); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized chain accepted: %v", err)
	}
}

func TestValidateLeafRejectsUnsafeCertificates(t *testing.T) {
	now := time.Now().UTC()
	weakRSA := &rsa.PublicKey{N: new(big.Int).Lsh(big.NewInt(1), 1023)}
	rsa2048 := &rsa.PublicKey{N: new(big.Int).Lsh(big.NewInt(1), 2047)}
	bigSerial := new(big.Int).Lsh(big.NewInt(1), MaxSerialBytes*8)

	tooManyNames := make([]string, MaxNames+1)
	for i := range tooManyNames {
		tooManyNames[i] = fmt.Sprintf("h%03d.example.com", i)
	}

	tests := []struct {
		name   string
		mutate func(*x509.Certificate)
		want   bool // true = accepted
	}{
		{"valid", func(*x509.Certificate) {}, true},
		{"valid rsa2048", func(l *x509.Certificate) { l.PublicKey = rsa2048 }, true},
		{"valid ed25519", func(l *x509.Certificate) { l.PublicKey = ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)) }, true},
		{"ca certificate", func(l *x509.Certificate) { l.IsCA = true }, false},
		{"ip san", func(l *x509.Certificate) { l.IPAddresses = []net.IP{net.ParseIP("10.0.0.1")} }, false},
		{"email san", func(l *x509.Certificate) { l.EmailAddresses = []string{"ops@example.com"} }, false},
		{"uri san", func(l *x509.Certificate) { l.URIs = []*url.URL{{Scheme: "https", Host: "example.com"}} }, false},
		{"too many sans", func(l *x509.Certificate) { l.DNSNames = tooManyNames }, false},
		{"duplicate san", func(l *x509.Certificate) { l.DNSNames = []string{"example.com", "EXAMPLE.com."} }, false},
		{"illegal san", func(l *x509.Certificate) { l.DNSNames = []string{"exa mple.com"} }, false},
		{"ip-like san", func(l *x509.Certificate) { l.DNSNames = []string{"10.0.0.1"} }, false},
		{"nil serial", func(l *x509.Certificate) { l.SerialNumber = nil }, false},
		{"zero serial", func(l *x509.Certificate) { l.SerialNumber = big.NewInt(0) }, false},
		{"oversized serial", func(l *x509.Certificate) { l.SerialNumber = bigSerial }, false},
		{"inverted window", func(l *x509.Certificate) {
			l.NotBefore = now.Add(time.Hour)
			l.NotAfter = now.Add(-time.Hour)
		}, false},
		{"lifetime too long", func(l *x509.Certificate) {
			l.NotBefore = now.Add(-time.Hour)
			l.NotAfter = l.NotBefore.Add(MaxCertificateLifetime + time.Hour)
		}, false},
		{"expired", func(l *x509.Certificate) {
			l.NotBefore = now.Add(-90 * 24 * time.Hour)
			l.NotAfter = now.Add(-time.Minute)
		}, false},
		{"not yet valid", func(l *x509.Certificate) { l.NotBefore = now.Add(10 * time.Minute) }, false},
		{"weak rsa", func(l *x509.Certificate) { l.PublicKey = weakRSA }, false},
		{"weak ecdsa", func(l *x509.Certificate) { l.PublicKey = &ecdsa.PublicKey{Curve: elliptic.P224()} }, false},
		{"unknown key", func(l *x509.Certificate) { l.PublicKey = struct{}{} }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			leaf := auditLeaf(now)
			tc.mutate(leaf)
			err := ValidateLeaf(leaf, now, 5*time.Minute)
			if tc.want && err != nil {
				t.Fatalf("ValidateLeaf rejected: %v", err)
			}
			if !tc.want {
				if err == nil {
					t.Fatal("ValidateLeaf accepted an unsafe certificate")
				}
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("error = %v, want ErrInvalid", err)
				}
			}
		})
	}
}

func TestValidateLeafNilAndPEMSizeCaps(t *testing.T) {
	if err := ValidateLeaf(nil, time.Now(), 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil leaf error = %v", err)
	}
	oversized := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: make([]byte, MaxPEMInputSize)})
	if _, err := ParseLeaf(oversized); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized PEM error = %v, want ErrInvalid", err)
	}
}
