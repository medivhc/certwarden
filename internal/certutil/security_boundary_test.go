package certutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestNormalizeNamesDNSBoundaries(t *testing.T) {
	exactLabel := strings.Repeat("a", maxLabelLength) + ".example.com"
	exactName := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	if len(exactName) != maxNameLength {
		t.Fatalf("test name length = %d, want %d", len(exactName), maxNameLength)
	}
	for _, name := range []string{
		"example.com",
		"localhost",
		"a-b.example.com",
		"*.example.com",
		"xn--mnchen-3ya.example",
		exactLabel,
		exactName,
	} {
		if _, err := NormalizeNames([]string{name}); err != nil {
			t.Errorf("NormalizeNames(%q) rejected a valid name: %v", name, err)
		}
	}

	overlongLabel := strings.Repeat("a", maxLabelLength+1) + ".example.com"
	overlongName := exactName + "a"
	for _, name := range []string{
		"",
		" ",
		"exa mple.com",
		"a\tb.example.com",
		"example..com",
		".example.com",
		"-bad.example.com",
		"bad-.example.com",
		"a_b.example.com",
		"a/b.example.com",
		"a\\b.example.com",
		"a\x00b.example.com",
		"192.0.2.1",
		"2001:db8::1",
		"*.com",
		"*",
		"*.example",
		"a*.example.com",
		"*.*.example.com",
		overlongLabel,
		overlongName,
	} {
		_, err := NormalizeNames([]string{name})
		if err == nil {
			t.Errorf("NormalizeNames(%q) accepted a malformed name", name)
			continue
		}
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("NormalizeNames(%q) error = %v, want ErrInvalid", name, err)
		}
	}
}

func TestNormalizeNamesDeduplicatesCanonicalForms(t *testing.T) {
	got, err := NormalizeNames([]string{"Example.COM.", "example.com"})
	if err != nil {
		t.Fatalf("NormalizeNames: %v", err)
	}
	if len(got) != 1 || got[0] != "example.com" {
		t.Fatalf("normalised names = %v, want [example.com]", got)
	}
	if _, err := NormalizeNames([]string{"EXAMPLE.com.."}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("double trailing dot error = %v, want ErrInvalid", err)
	}
}

func TestValidateValidityZeroAndSkewEdges(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	skew := 5 * time.Minute
	cases := []struct {
		name      string
		notBefore time.Time
		notAfter  time.Time
		wantErr   bool
	}{
		{"valid", now.Add(-time.Hour), now.Add(time.Hour), false},
		{"one nanosecond left", now.Add(-time.Hour), now.Add(time.Nanosecond), false},
		{"expires now", now.Add(-time.Hour), now, true},
		{"expired by nanosecond", now.Add(-time.Hour), now.Add(-time.Nanosecond), true},
		{"not before exactly skew", now.Add(skew), now.Add(time.Hour), false},
		{"not before beyond skew", now.Add(skew + time.Nanosecond), now.Add(time.Hour), true},
		{"inverted future window", now.Add(time.Minute), now.Add(30 * time.Second), true},
		{"zero length window", now.Add(time.Hour), now.Add(time.Hour), true},
		{"zero times", time.Time{}, time.Time{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			leaf := &x509.Certificate{NotBefore: tc.notBefore, NotAfter: tc.notAfter}
			err := ValidateValidity(leaf, now, skew)
			if tc.wantErr && err == nil {
				t.Fatal("accepted an invalid validity window")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("rejected a valid window: %v", err)
			}
			if err != nil && !errors.Is(err, ErrInvalid) {
				t.Fatalf("error = %v, want ErrInvalid", err)
			}
		})
	}
	if err := ValidateValidity(nil, now, skew); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil certificate error = %v, want ErrInvalid", err)
	}
}

func TestValidateLeafProfileBoundaries(t *testing.T) {
	uri, err := url.Parse("spiffe://example.com/workload")
	if err != nil {
		t.Fatalf("parse uri: %v", err)
	}
	cases := []struct {
		name    string
		leaf    *x509.Certificate
		wantErr bool
	}{
		{"end entity", &x509.Certificate{DNSNames: []string{"example.com"}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}, false},
		{"no eku", &x509.Certificate{DNSNames: []string{"example.com"}, KeyUsage: x509.KeyUsageDigitalSignature}, false},
		{"any eku", &x509.Certificate{KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}, false},
		{"no key usage", &x509.Certificate{}, true},
		{"key encipherment only", &x509.Certificate{KeyUsage: x509.KeyUsageKeyEncipherment}, true},
		{"ca certificate", &x509.Certificate{IsCA: true, BasicConstraintsValid: true}, true},
		{"cert sign usage", &x509.Certificate{KeyUsage: x509.KeyUsageCertSign}, true},
		{"key agreement only", &x509.Certificate{KeyUsage: x509.KeyUsageKeyAgreement}, true},
		{"ip san", &x509.Certificate{IPAddresses: []net.IP{net.ParseIP("10.0.0.1")}}, true},
		{"email san", &x509.Certificate{EmailAddresses: []string{"ops@example.com"}}, true},
		{"uri san", &x509.Certificate{URIs: []*url.URL{uri}}, true},
		{"client auth only", &x509.Certificate{ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateLeafProfile(tc.leaf)
			if tc.wantErr && err == nil {
				t.Fatal("accepted an invalid leaf profile")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("rejected a valid leaf profile: %v", err)
			}
			if err != nil && !errors.Is(err, ErrInvalid) {
				t.Fatalf("error = %v, want ErrInvalid", err)
			}
		})
	}
	if err := ValidateLeafProfile(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil certificate error = %v, want ErrInvalid", err)
	}
}

type chainTestCert struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newChainTestCert(t *testing.T, tmpl, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) *chainTestCert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	signerCert, signerKey := tmpl, key
	if parent != nil {
		signerCert, signerKey = parent, parentKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signerCert, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return &chainTestCert{
		cert: cert,
		key:  key,
		pem:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}
}

func chainTestRoot(t *testing.T, maxPathLen int, maxPathLenZero bool) *chainTestCert {
	return newChainTestCert(t, &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		MaxPathLen:            maxPathLen,
		MaxPathLenZero:        maxPathLenZero,
	}, nil, nil)
}

func chainTestIntermediate(t *testing.T, parent *chainTestCert) *chainTestCert {
	return newChainTestCert(t, &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "Test Intermediate"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(12 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}, parent.cert, parent.key)
}

func chainTestLeaf(t *testing.T, parent *chainTestCert) *chainTestCert {
	return newChainTestCert(t, &x509.Certificate{
		SerialNumber:          big.NewInt(3),
		Subject:               pkix.Name{CommonName: "example.com"},
		DNSNames:              []string{"example.com"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, parent.cert, parent.key)
}

func TestValidateChainBoundaries(t *testing.T) {
	root := chainTestRoot(t, 1, false)
	intermediate := chainTestIntermediate(t, root)
	leaf := chainTestLeaf(t, intermediate)

	if err := ValidateChain(leaf.cert, []*x509.Certificate{intermediate.cert, root.cert}); err != nil {
		t.Fatalf("valid chain rejected: %v", err)
	}

	// An empty chain is only acceptable when the leaf signs itself.
	selfSigned := newChainTestCert(t, &x509.Certificate{
		SerialNumber:          big.NewInt(5),
		Subject:               pkix.Name{CommonName: "self-signed.example"},
		DNSNames:              []string{"self-signed.example"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, nil, nil)
	if err := ValidateChain(selfSigned.cert, nil); err != nil {
		t.Fatalf("self-signed leaf rejected with empty chain: %v", err)
	}
	if err := ValidateChain(leaf.cert, nil); err == nil {
		t.Fatal("CA-signed leaf accepted with an empty chain")
	}

	otherRoot := chainTestRoot(t, 1, false)
	cases := []struct {
		name  string
		chain []*x509.Certificate
	}{
		{"wrong order", []*x509.Certificate{root.cert, intermediate.cert}},
		{"unrelated issuer", []*x509.Certificate{otherRoot.cert}},
		{"duplicate leaf", []*x509.Certificate{leaf.cert, intermediate.cert, root.cert}},
		{"duplicate parent", []*x509.Certificate{intermediate.cert, intermediate.cert, root.cert}},
		{"nil certificate", []*x509.Certificate{nil}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateChain(leaf.cert, tc.chain); err == nil {
				t.Fatal("accepted an invalid chain")
			}
		})
	}
	if err := ValidateChain(leaf.cert, make([]*x509.Certificate, maxChainCertificates+1)); err == nil {
		t.Fatal("accepted an oversized chain")
	}
	if err := ValidateChain(leaf.cert, []*x509.Certificate{root.cert}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("error = %v, want ErrInvalid", err)
	}
}

func TestValidateChainPathLength(t *testing.T) {
	root := chainTestRoot(t, 0, true)
	intermediate := chainTestIntermediate(t, root)
	leaf := chainTestLeaf(t, intermediate)

	if err := ValidateChain(leaf.cert, []*x509.Certificate{intermediate.cert, root.cert}); err == nil {
		t.Fatal("accepted a chain that exceeds the root path length constraint")
	}
	if err := ValidateChain(leaf.cert, []*x509.Certificate{intermediate.cert}); err != nil {
		t.Fatalf("chain below the violating root rejected: %v", err)
	}
}

func TestValidateChainRejectsNonCAIssuer(t *testing.T) {
	notCA := newChainTestCert(t, &x509.Certificate{
		SerialNumber:          big.NewInt(4),
		Subject:               pkix.Name{CommonName: "not a CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		BasicConstraintsValid: true,
	}, nil, nil)
	leaf := chainTestLeaf(t, notCA)

	if err := ValidateChain(leaf.cert, []*x509.Certificate{notCA.cert}); err == nil {
		t.Fatal("accepted a non-CA issuer")
	}
}

func TestValidateSignatureAlgorithms(t *testing.T) {
	insecure := []x509.SignatureAlgorithm{
		x509.UnknownSignatureAlgorithm,
		x509.MD2WithRSA,
		x509.MD5WithRSA,
		x509.SHA1WithRSA,
		x509.DSAWithSHA1,
		x509.ECDSAWithSHA1,
	}
	for _, alg := range insecure {
		if err := validateSignatureAlgorithm(&x509.Certificate{SignatureAlgorithm: alg}); !errors.Is(err, ErrInvalid) {
			t.Errorf("algorithm %s error = %v, want ErrInvalid", alg, err)
		}
	}
	secure := []x509.SignatureAlgorithm{
		x509.SHA256WithRSA,
		x509.SHA384WithRSA,
		x509.SHA512WithRSA,
		x509.SHA256WithRSAPSS,
		x509.SHA384WithRSAPSS,
		x509.SHA512WithRSAPSS,
		x509.ECDSAWithSHA256,
		x509.ECDSAWithSHA384,
		x509.ECDSAWithSHA512,
		x509.PureEd25519,
	}
	for _, alg := range secure {
		if err := validateSignatureAlgorithm(&x509.Certificate{SignatureAlgorithm: alg}); err != nil {
			t.Errorf("algorithm %s rejected: %v", alg, err)
		}
	}
}

func TestParseChainBoundaries(t *testing.T) {
	_, certPEM, _ := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)

	if _, err := ParseChain(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty chain error = %v, want ErrInvalid", err)
	}
	if _, err := ParseChain([]byte("not pem")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("garbage chain error = %v, want ErrInvalid", err)
	}
	if _, err := ParseChain(append(append([]byte(nil), certPEM...), []byte("GARBAGE")...)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("trailing garbage error = %v, want ErrInvalid", err)
	}
	if _, err := ParseChain(bytesRepeat(certPEM, maxChainCertificates+1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized chain error = %v, want ErrInvalid", err)
	}
	if _, err := ParseChain(make([]byte, maxPEMInputSize+1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized PEM error = %v, want ErrInvalid", err)
	}

	// Non-certificate PEM blocks must not be smuggled into a stored chain.
	withBlock := append(append([]byte(nil), certPEM...), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")})...)
	if _, err := ParseChain(withBlock); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseChain with a key block error = %v, want ErrInvalid", err)
	}
}

func TestParseLeafBoundaries(t *testing.T) {
	_, certPEM, _ := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)

	if _, err := ParseLeaf(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty leaf error = %v, want ErrInvalid", err)
	}
	if _, err := ParseLeaf(make([]byte, maxPEMInputSize+1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized leaf error = %v, want ErrInvalid", err)
	}
	// cert.pem must be exactly one certificate; bundles go through ParseChain.
	if _, err := ParseLeaf(append(append([]byte(nil), certPEM...), certPEM...)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseLeaf with a trailing certificate error = %v, want ErrInvalid", err)
	}
}

func TestParsePrivateKeyBoundaries(t *testing.T) {
	_, _, keyPEM := testKeyAndCert(t, "example.com", []string{"example.com"}, 1)
	if _, err := ParsePrivateKey(keyPEM); err != nil {
		t.Fatalf("ParsePrivateKey: %v", err)
	}
	if _, err := ParsePrivateKey(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty key error = %v, want ErrInvalid", err)
	}
	if _, err := ParsePrivateKey([]byte("not pem")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("garbage key error = %v, want ErrInvalid", err)
	}
	if _, err := ParsePrivateKey(make([]byte, maxPEMInputSize+1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized key error = %v, want ErrInvalid", err)
	}
	encrypted := pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte("x")})
	if _, err := ParsePrivateKey(encrypted); !errors.Is(err, ErrInvalid) {
		t.Fatalf("encrypted key error = %v, want ErrInvalid", err)
	}
}

func bytesRepeat(data []byte, n int) []byte {
	out := make([]byte, 0, len(data)*n)
	for i := 0; i < n; i++ {
		out = append(out, data...)
	}
	return out
}
