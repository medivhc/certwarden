package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/model"
)

// fakeACME is a deterministic in-process ACME server. It implements only the
// endpoints exercised by the issuer: new-account, new-order, authorization,
// dns-01 challenge, finalize (CSR signing), certificate download, and revoke.
// It does not verify JWS signatures or nonces; the goal is to exercise the
// certwarden/lego integration without network access.
type fakeACME struct {
	caKey  *ecdsa.PrivateKey
	caCert *x509.Certificate
	caPEM  []byte
	roots  *x509.CertPool

	serial int64
	nonce  atomic.Int64

	mu       sync.Mutex
	domains  []string
	tokens   []string
	challOK  []bool
	orderSeq int

	accountCalls int
	sawEAB       bool

	leafPEM      []byte
	chainPEM     []byte
	revokedDER   []byte
	revokeReason *uint
}

func newFakeACME(t *testing.T) *fakeACME {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ca key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Fake ACME Root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create ca: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse ca: %v", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return &fakeACME{
		caKey:  caKey,
		caCert: cert,
		caPEM:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		roots:  roots,
		serial: 100,
	}
}

func (f *fakeACME) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Replay-Nonce", fmt.Sprintf("nonce-%d", f.nonce.Add(1)))
	base := "https://" + r.Host

	switch {
	case r.URL.Path == "/directory" && r.Method == http.MethodGet:
		f.writeJSON(w, http.StatusOK, map[string]string{
			"newNonce":   base + "/nonce",
			"newAccount": base + "/new-account",
			"newOrder":   base + "/new-order",
			"revokeCert": base + "/revoke-cert",
		})

	case r.URL.Path == "/nonce" && r.Method == http.MethodHead:
		w.WriteHeader(http.StatusOK)

	case r.URL.Path == "/new-account" && r.Method == http.MethodPost:
		payload, err := decodeJWSPayload(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			Contact              []string        `json:"contact"`
			TermsOfServiceAgreed bool            `json:"termsOfServiceAgreed"`
			OnlyReturnExisting   bool            `json:"onlyReturnExisting"`
			ExternalAccount      json.RawMessage `json:"externalAccountBinding"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.accountCalls++
		if len(req.ExternalAccount) > 0 && string(req.ExternalAccount) != "null" {
			f.sawEAB = true
		}
		f.mu.Unlock()
		w.Header().Set("Location", base+"/account/1")
		f.writeJSON(w, http.StatusCreated, map[string]any{
			"status":  "valid",
			"contact": req.Contact,
			"orders":  base + "/account/1/orders",
		})

	case r.URL.Path == "/new-order" && r.Method == http.MethodPost:
		payload, err := decodeJWSPayload(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			Identifiers []struct {
				Type  string `json:"type"`
				Value string `json:"value"`
			} `json:"identifiers"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.orderSeq++
		seq := f.orderSeq
		f.domains = f.domains[:0]
		f.tokens = f.tokens[:0]
		f.challOK = f.challOK[:0]
		for i, ident := range req.Identifiers {
			f.domains = append(f.domains, ident.Value)
			f.tokens = append(f.tokens, fmt.Sprintf("token-%d-%d", seq, i))
			f.challOK = append(f.challOK, false)
		}
		authorizations := make([]string, len(req.Identifiers))
		for i := range req.Identifiers {
			authorizations[i] = fmt.Sprintf("%s/authz/%d", base, i)
		}
		f.mu.Unlock()

		w.Header().Set("Location", fmt.Sprintf("%s/order/%d", base, seq))
		f.writeJSON(w, http.StatusCreated, map[string]any{
			"status":         "pending",
			"identifiers":    req.Identifiers,
			"authorizations": authorizations,
			"finalize":       base + "/finalize/1",
		})

	case strings.HasPrefix(r.URL.Path, "/authz/") && r.Method == http.MethodPost:
		idx, err := pathIndex(r.URL.Path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		domain := f.domains[idx]
		token := f.tokens[idx]
		status := "pending"
		if f.challOK[idx] {
			status = "valid"
		}
		f.mu.Unlock()
		f.writeJSON(w, http.StatusOK, map[string]any{
			"status":     status,
			"identifier": map[string]string{"type": "dns", "value": domain},
			"challenges": []map[string]any{{
				"type":   "dns-01",
				"url":    fmt.Sprintf("%s/challenge/%d", base, idx),
				"token":  token,
				"status": status,
			}},
		})

	case strings.HasPrefix(r.URL.Path, "/challenge/") && r.Method == http.MethodPost:
		idx, err := pathIndex(r.URL.Path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		token := f.tokens[idx]
		f.challOK[idx] = true
		f.mu.Unlock()
		w.Header().Set("Link", fmt.Sprintf("<%s/authz/%d>; rel=\"up\"", base, idx))
		f.writeJSON(w, http.StatusOK, map[string]any{
			"type":   "dns-01",
			"url":    fmt.Sprintf("%s/challenge/%d", base, idx),
			"token":  token,
			"status": "valid",
		})

	case r.URL.Path == "/finalize/1" && r.Method == http.MethodPost:
		payload, err := decodeJWSPayload(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			CSR string `json:"csr"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		csrDER, err := base64.RawURLEncoding.DecodeString(req.CSR)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		csr, err := x509.ParseCertificateRequest(csrDER)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := csr.CheckSignature(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		names := csr.DNSNames
		if len(names) == 0 && csr.Subject.CommonName != "" {
			names = []string{csr.Subject.CommonName}
		}
		leafPEM, chainPEM, err := f.signCSR(csr, names)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		f.mu.Lock()
		f.leafPEM, f.chainPEM = leafPEM, chainPEM
		f.mu.Unlock()
		f.writeJSON(w, http.StatusOK, map[string]any{
			"status":         "valid",
			"finalize":       base + "/finalize/1",
			"certificate":    base + "/cert/1",
			"authorizations": []string{base + "/authz/0"},
		})

	case r.URL.Path == "/cert/1" && r.Method == http.MethodPost:
		f.mu.Lock()
		data := append(append([]byte(nil), f.leafPEM...), f.chainPEM...)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)

	case r.URL.Path == "/revoke-cert" && r.Method == http.MethodPost:
		payload, err := decodeJWSPayload(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			Certificate string `json:"certificate"`
			Reason      *uint  `json:"reason"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		der, err := base64.RawURLEncoding.DecodeString(req.Certificate)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.revokedDER = der
		f.revokeReason = req.Reason
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)

	default:
		http.Error(w, "not found: "+r.URL.Path, http.StatusNotFound)
	}
}

func (f *fakeACME) signCSR(csr *x509.CertificateRequest, names []string) (leafPEM, chainPEM []byte, err error) {
	serial := atomic.AddInt64(&f.serial, 1)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: csr.Subject.CommonName},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(90 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, f.caCert, csr.PublicKey, f.caKey)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), f.caPEM, nil
}

func (f *fakeACME) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (f *fakeACME) leaf() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.leafPEM...)
}

func (f *fakeACME) stats() (accountCalls int, sawEAB bool, revokeReason *uint, revokedDER []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var reason *uint
	if f.revokeReason != nil {
		r := *f.revokeReason
		reason = &r
	}
	return f.accountCalls, f.sawEAB, reason, append([]byte(nil), f.revokedDER...)
}

func decodeJWSPayload(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var jws struct {
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(body, &jws); err != nil {
		return nil, fmt.Errorf("decode jws: %w", err)
	}
	if jws.Payload == "" {
		return nil, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(jws.Payload)
	if err != nil {
		return nil, fmt.Errorf("decode jws payload: %w", err)
	}
	return payload, nil
}

func pathIndex(path string) (int, error) {
	raw := path[strings.LastIndex(path, "/")+1:]
	idx, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("parse path index %q: %w", path, err)
	}
	return idx, nil
}

// recordingDNSProvider records every presented TXT record so the test can
// verify the DNS-01 adapter performed the expected writes.
type recordingDNSProvider struct {
	mu        sync.Mutex
	presented map[string]string
	cleanups  map[string]string
}

func newRecordingDNSProvider() *recordingDNSProvider {
	return &recordingDNSProvider{
		presented: make(map[string]string),
		cleanups:  make(map[string]string),
	}
}

func (p *recordingDNSProvider) Present(_ context.Context, fqdn, value string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.presented[fqdn] = value
	return nil
}

func (p *recordingDNSProvider) CleanUp(_ context.Context, fqdn, value string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cleanups[fqdn] = value
	return nil
}

func (p *recordingDNSProvider) CheckPropagation(context.Context, string, string) error { return nil }

func (p *recordingDNSProvider) snapshot() (presented, cleanups map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	presented = make(map[string]string, len(p.presented))
	for k, v := range p.presented {
		presented[k] = v
	}
	cleanups = make(map[string]string, len(p.cleanups))
	for k, v := range p.cleanups {
		cleanups[k] = v
	}
	return presented, cleanups
}

func TestLegoIssuerEndToEndWithFakeCA(t *testing.T) {
	// Avoid lego's CNAME resolution, which would query external DNS servers.
	t.Setenv("LEGO_DISABLE_CNAME_SUPPORT", "true")

	fake := newFakeACME(t)
	server := httptest.NewTLSServer(fake)
	t.Cleanup(server.Close)

	provider := newRecordingDNSProvider()
	issuer, err := NewLegoIssuerWithConfig(Config{
		CAs: []CAConfig{{
			Name:         "fake",
			DirectoryURL: server.URL + "/directory",
			Email:        "ops@example.com",
		}},
		HTTPClient:              server.Client(),
		IssuedRootCAs:           fake.roots,
		CertificatePEM:          func(context.Context, string) ([]byte, error) { return fake.leaf(), nil },
		SkipDNSPropagationCheck: true,
		DNSPropagationInterval:  10 * time.Millisecond,
		DNSProviders: DNSProviderResolverFunc(func(_ context.Context, name string) (dns.DNSProvider, error) {
			if name != "fake-dns" {
				return nil, fmt.Errorf("unexpected provider %q", name)
			}
			return provider, nil
		}),
	})
	if err != nil {
		t.Fatalf("new issuer: %v", err)
	}

	ctx := context.Background()
	account, err := issuer.EnsureAccount(ctx, AccountRequest{})
	if err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	if account.ID == "" || account.KID == "" {
		t.Fatalf("account = %+v, want ID and KID", account)
	}
	if account.CAName != "fake" || account.DirectoryURL != server.URL+"/directory" {
		t.Fatalf("account CA = %q/%q", account.CAName, account.DirectoryURL)
	}

	// A second call must reuse the persisted account instead of registering.
	reused, err := issuer.EnsureAccount(ctx, AccountRequest{})
	if err != nil {
		t.Fatalf("reuse account: %v", err)
	}
	if reused.ID != account.ID {
		t.Fatalf("reused ID = %q, want %q", reused.ID, account.ID)
	}

	names := []string{"example.com", "www.example.com"}
	result, err := issuer.Issue(ctx, IssueRequest{
		AccountID:   account.ID,
		Names:       names,
		DNSProvider: "fake-dns",
	})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if len(result.CertPEM) == 0 || len(result.PrivateKeyPEM) == 0 {
		t.Fatal("missing certificate or private key")
	}
	if string(result.FullchainPEM) != string(result.CertPEM)+string(result.ChainPEM) {
		t.Fatal("fullchain is not cert+chain")
	}
	if result.Serial != "101" {
		t.Fatalf("serial = %q, want 101", result.Serial)
	}
	if result.Fingerprint == "" || !result.NotAfter.After(result.NotBefore) {
		t.Fatalf("invalid metadata: %+v", result)
	}

	presented, cleanups := provider.snapshot()
	for _, domain := range names {
		fqdn := "_acme-challenge." + domain + "."
		value, ok := presented[fqdn]
		if !ok {
			t.Fatalf("no TXT record presented for %s (got %v)", fqdn, presented)
		}
		if len(value) != 43 {
			t.Fatalf("TXT value %q is not a base64url SHA-256 digest", value)
		}
		if cleanups[fqdn] != value {
			t.Fatalf("cleanup for %s = %q, want %q", fqdn, cleanups[fqdn], value)
		}
	}

	accountCalls, _, _, _ := fake.stats()
	if accountCalls != 1 {
		t.Fatalf("account registrations = %d, want 1", accountCalls)
	}

	leafPEM := result.CertPEM
	if err := issuer.Revoke(ctx, &model.Certificate{ID: "cert_1"}, RevocationKeyCompromise); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	_, _, reason, revokedDER := fake.stats()
	if reason == nil || *reason != uint(RevocationKeyCompromise) {
		t.Fatalf("revocation reason = %v, want %d", reason, RevocationKeyCompromise)
	}
	block, _ := pem.Decode(leafPEM)
	if block == nil || string(block.Bytes) != string(revokedDER) {
		t.Fatal("revoked DER does not match the issued leaf certificate")
	}
}

// TestLegoIssuerFailsWhenCAUnavailable is the reproducible CA-disconnect
// drill: the account is valid and DNS is mocked, then the CA listener is
// stopped immediately before issuance. The issuer must return an error instead
// of hanging or panicking, which lets the renewal scheduler record a failure,
// emit the webhook alert, and schedule retry backoff.
func TestLegoIssuerFailsWhenCAUnavailable(t *testing.T) {
	t.Setenv("LEGO_DISABLE_CNAME_SUPPORT", "true")

	fake := newFakeACME(t)
	server := httptest.NewTLSServer(fake)
	provider := newRecordingDNSProvider()
	issuer, err := NewLegoIssuerWithConfig(Config{
		CAs: []CAConfig{{
			Name:         "fake",
			DirectoryURL: server.URL + "/directory",
			Email:        "ops@example.com",
		}},
		HTTPClient:              server.Client(),
		IssuedRootCAs:           fake.roots,
		DNSProviders:            DNSProviderResolverFunc(func(context.Context, string) (dns.DNSProvider, error) { return provider, nil }),
		SkipDNSPropagationCheck: true,
		DNSPropagationInterval:  10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("new issuer: %v", err)
	}
	account, err := issuer.EnsureAccount(context.Background(), AccountRequest{})
	if err != nil {
		t.Fatalf("ensure account: %v", err)
	}

	server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := issuer.Issue(ctx, IssueRequest{
		AccountID:   account.ID,
		Names:       []string{"offline.example"},
		DNSProvider: "fake-dns",
	}); err == nil {
		t.Fatal("Issue succeeded after the CA listener was stopped")
	}
}

func TestLegoIssuerEnsureAccountWithEAB(t *testing.T) {
	t.Setenv("LEGO_DISABLE_CNAME_SUPPORT", "true")

	fake := newFakeACME(t)
	server := httptest.NewTLSServer(fake)
	t.Cleanup(server.Close)

	issuer, err := NewLegoIssuerWithConfig(Config{
		CAs: []CAConfig{{
			Name:         "eab-ca",
			DirectoryURL: server.URL + "/directory",
			Email:        "ops@example.com",
			EABKID:       "kid-123",
			// A 32-byte HMAC key, encoded the way ZeroSSL ships it.
			EABHMAC: []byte(base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))),
		}},
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatalf("new issuer: %v", err)
	}
	account, err := issuer.EnsureAccount(context.Background(), AccountRequest{})
	if err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	if account.KID == "" {
		t.Fatal("missing account KID")
	}
	_, sawEAB, _, _ := fake.stats()
	if !sawEAB {
		t.Fatal("new-account request did not include an externalAccountBinding")
	}
}
