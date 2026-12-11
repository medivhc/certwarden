// Package certrepo owns certificate version persistence: validation, private-key
// encryption, file layout, and atomic current-version switching.
package certrepo

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/idna"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

const nameValidationSkew = 5 * time.Minute

var certIDPattern = regexp.MustCompile(`^cert_[0-9a-z]{20,}$`)

// IssueMeta describes the logical certificate that receives a new version.
type IssueMeta struct {
	// CertificateID selects an existing logical certificate for a renewal. An
	// empty value creates a new certificate.
	CertificateID string
	PrimaryDomain string
	Names         []string
	KeyType       protocol.KeyType
	OrderID       string
}

// Service stores issued certificates and serves current versions.
type Service struct {
	store   store.Store
	master  *cryptox.MasterKey
	dataDir string
	now     func() time.Time
}

// NewService constructs a certificate repository service.
func NewService(s store.Store, master *cryptox.MasterKey, dataDir string) *Service {
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	return &Service{store: s, master: master, dataDir: dataDir, now: time.Now}
}

// SaveIssued validates an issuance result, encrypts the key, writes immutable
// files, and switches the current version in one transaction.
func (s *Service) SaveIssued(ctx context.Context, result *acme.IssueResult, meta IssueMeta) (_ *model.Certificate, err error) {
	ctx, _ = tracing.Start(ctx, "cert.save")
	tracing.Emit(ctx, tracing.LevelInfo, "cert.save.start",
		tracing.Str("cert_id", meta.CertificateID),
		tracing.Str("primary_domain", meta.PrimaryDomain),
		tracing.Int("names", int64(len(meta.Names))),
	)
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "cert.save.error", err, tracing.Str("cert_id", meta.CertificateID))
		}
		tracing.End(ctx)
	}()
	if s == nil || s.store == nil {
		return nil, errors.New("certrepo: store is not configured")
	}
	if s.master == nil {
		return nil, errors.New("certrepo: master key is not configured")
	}
	if result == nil {
		return nil, errors.New("certrepo: issue result is required")
	}
	if s.dataDir == "" {
		return nil, errors.New("certrepo: data directory is not configured")
	}
	now := s.now().UTC()
	names, err := normalizeNames(meta.Names)
	if err != nil {
		return nil, err
	}
	primary := normalizeName(meta.PrimaryDomain)
	if primary == "" {
		return nil, errors.New("certrepo: primary domain is required")
	}
	if !containsName(names, primary) {
		return nil, fmt.Errorf("certrepo: primary domain %q is not one of the SANs", meta.PrimaryDomain)
	}
	leaf, fullchain, err := validateIssued(result, names, now)
	if err != nil {
		return nil, err
	}
	if err := validateKeyType(meta.KeyType, leaf); err != nil {
		return nil, err
	}

	certID := meta.CertificateID
	if certID == "" {
		certID = "cert_" + randomHex(10)
	}
	if !certIDPattern.MatchString(certID) {
		return nil, fmt.Errorf("certrepo: invalid certificate id %q", certID)
	}

	version := 1
	if meta.CertificateID != "" {
		cur, err := s.store.GetCurrentVersion(ctx, certID)
		switch {
		case err == nil:
			version = cur.Version + 1
		case errors.Is(err, store.ErrNotFound):
			version = 1
		default:
			return nil, fmt.Errorf("certrepo: load current version: %w", err)
		}
	}

	fingerprint := fingerprint(leaf)
	serial := formatSerial(leaf)
	envelope, err := s.master.Encrypt(certID, version, result.PrivateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("certrepo: encrypt private key: %w", err)
	}

	finalDir, err := s.writeVersion(certID, version, versionFiles{
		certPEM:      result.CertPEM,
		chainPEM:     result.ChainPEM,
		fullchainPEM: fullchain,
		privKeyEnc:   envelope,
		meta: versionMeta{
			CertificateID:     certID,
			Version:           version,
			PrimaryDomain:     meta.PrimaryDomain,
			Names:             names,
			KeyType:           meta.KeyType,
			Issuer:            leaf.Issuer.String(),
			Serial:            serial,
			FingerprintSHA256: fingerprint,
			NotBefore:         leaf.NotBefore.UTC(),
			NotAfter:          leaf.NotAfter.UTC(),
			IssuedAt:          now,
		},
	})
	if err != nil {
		return nil, err
	}

	cert := &model.Certificate{
		ID:                certID,
		PrimaryDomain:     primary,
		KeyType:           meta.KeyType,
		Issuer:            leaf.Issuer.String(),
		Serial:            serial,
		FingerprintSHA256: fingerprint,
		NotBefore:         leaf.NotBefore.UTC(),
		NotAfter:          leaf.NotAfter.UTC(),
		Status:            model.CertificateActive,
		OrderID:           meta.OrderID,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	versionRecord := &model.CertificateVersion{
		CertificateID:     certID,
		Version:           version,
		CertPEMPath:       filepath.Join(finalDir, "cert.pem"),
		ChainPEMPath:      filepath.Join(finalDir, "chain.pem"),
		FullchainPEMPath:  filepath.Join(finalDir, "fullchain.pem"),
		PrivKeyEncPath:    filepath.Join(finalDir, "privkey.pem.enc"),
		KeyWrap:           cryptox.KeyWrapAESGCM + ":" + s.master.ID,
		Serial:            serial,
		FingerprintSHA256: fingerprint,
		NotBefore:         leaf.NotBefore.UTC(),
		NotAfter:          leaf.NotAfter.UTC(),
		IssuedAt:          now,
		OrderID:           meta.OrderID,
		IsCurrent:         true,
		CreatedAt:         now,
	}
	saved, err := s.store.SaveCertificateVersion(ctx, store.CertificateVersionInput{
		Certificate: cert,
		Names:       names,
		Version:     versionRecord,
	})
	if err != nil {
		_ = os.RemoveAll(finalDir)
		return nil, fmt.Errorf("certrepo: persist version: %w", err)
	}
	// The plaintext key has served its purpose; clear the caller's buffer so it
	// does not linger in memory after a successful save.
	for i := range result.PrivateKeyPEM {
		result.PrivateKeyPEM[i] = 0
	}
	tracing.Emit(ctx, tracing.LevelInfo, "cert.save.done",
		tracing.Str("cert_id", saved.ID),
		tracing.Int("version", int64(version)),
		tracing.Str("primary_domain", saved.PrimaryDomain),
		tracing.Str("fingerprint_sha256", saved.FingerprintSHA256),
	)
	return saved, nil
}

// Get returns a logical certificate.
func (s *Service) Get(ctx context.Context, certID string) (*model.Certificate, error) {
	return s.store.GetCertificate(ctx, certID)
}

// CurrentVersion returns the current immutable version.
func (s *Service) CurrentVersion(ctx context.Context, certID string) (*model.CertificateVersion, error) {
	return s.store.GetCurrentVersion(ctx, certID)
}

// FindForName returns active certificates whose SANs cover name.
func (s *Service) FindForName(ctx context.Context, name string) ([]*model.Certificate, error) {
	name = normalizeName(name)
	candidates, err := s.store.FindCertificatesForName(ctx, name)
	if err != nil {
		return nil, err
	}
	out := make([]*model.Certificate, 0, len(candidates))
	for _, cert := range candidates {
		names, err := s.store.ListCertificateNames(ctx, cert.ID)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			if auth.Covers(n, name) {
				out = append(out, cert)
				break
			}
		}
	}
	return out, nil
}

// ListExpiring returns active certificates expiring before the cutoff.
func (s *Service) ListExpiring(ctx context.Context, before time.Time) ([]*model.Certificate, error) {
	return s.store.ListExpiring(ctx, before)
}

// GC removes old versions according to the retention policy. keep is the total
// number of versions to keep and is at least 2 (current + previous).
func (s *Service) GC(ctx context.Context, certID string, keep int) (err error) {
	ctx, _ = tracing.Start(ctx, "cert.gc")
	removed := 0
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "cert.gc.error", err, tracing.Str("cert_id", certID))
		} else {
			tracing.Emit(ctx, tracing.LevelInfo, "cert.gc.done",
				tracing.Str("cert_id", certID),
				tracing.Int("keep", int64(keep)),
				tracing.Int("removed", int64(removed)),
			)
		}
		tracing.End(ctx)
	}()
	tracing.Emit(ctx, tracing.LevelInfo, "cert.gc.start", tracing.Str("cert_id", certID), tracing.Int("keep", int64(keep)))
	if keep < 2 {
		keep = 2
	}
	versions, err := s.store.ListVersions(ctx, certID)
	if err != nil {
		return err
	}
	if len(versions) <= keep {
		return nil
	}
	root := filepath.Join(s.dataDir, "certs", certID)
	for _, v := range versions[keep:] {
		if v.IsCurrent {
			continue
		}
		if err := s.store.DeleteVersion(ctx, v.ID); err != nil {
			return fmt.Errorf("certrepo: delete version %s: %w", v.ID, err)
		}
		dir := filepath.Dir(v.CertPEMPath)
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.Contains(rel, string(filepath.Separator)) {
			return fmt.Errorf("certrepo: refusing to remove path outside %s: %s", root, dir)
		}
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("certrepo: remove version files %s: %w", dir, err)
		}
		removed++
	}
	return nil
}

// BuildBundle assembles the current version and seals its private key for one
// agent X25519 public key.
func (s *Service) BuildBundle(ctx context.Context, certID string, recipient [32]byte) (_ *protocol.Bundle, err error) {
	ctx, _ = tracing.Start(ctx, "bundle.build")
	tracing.Emit(ctx, tracing.LevelInfo, "bundle.build.start", tracing.Str("cert_id", certID))
	defer func() {
		if err != nil {
			tracing.EmitError(ctx, "bundle.build.error", err, tracing.Str("cert_id", certID))
		}
		tracing.End(ctx)
	}()
	if s.master == nil {
		return nil, errors.New("certrepo: master key is not configured")
	}
	cert, err := s.store.GetCertificate(ctx, certID)
	if err != nil {
		return nil, err
	}
	version, err := s.store.GetCurrentVersion(ctx, certID)
	if err != nil {
		return nil, err
	}
	names, err := s.store.ListCertificateNames(ctx, certID)
	if err != nil {
		return nil, err
	}
	chainPEM, err := os.ReadFile(version.ChainPEMPath)
	if err != nil {
		return nil, fmt.Errorf("certrepo: read chain: %w", err)
	}
	fullchainPEM, err := os.ReadFile(version.FullchainPEMPath)
	if err != nil {
		return nil, fmt.Errorf("certrepo: read fullchain: %w", err)
	}
	envelope, err := os.ReadFile(version.PrivKeyEncPath)
	if err != nil {
		return nil, fmt.Errorf("certrepo: read encrypted key: %w", err)
	}
	keyPEM, err := s.master.Decrypt(certID, version.Version, envelope)
	if err != nil {
		return nil, fmt.Errorf("certrepo: decrypt private key: %w", err)
	}
	sealed, err := cryptox.SealPrivateKey(recipient, keyPEM)
	for i := range keyPEM {
		keyPEM[i] = 0
	}
	if err != nil {
		return nil, err
	}
	bundle := &protocol.Bundle{
		Schema:            protocol.BundleSchema,
		CertificateID:     cert.ID,
		Version:           version.Version,
		PrimaryDomain:     cert.PrimaryDomain,
		Names:             names,
		Issuer:            cert.Issuer,
		Serial:            version.Serial,
		NotBefore:         version.NotBefore.UTC(),
		NotAfter:          version.NotAfter.UTC(),
		FingerprintSHA256: version.FingerprintSHA256,
		ChainPEM:          string(chainPEM),
		FullchainPEM:      string(fullchainPEM),
		SealedPrivateKey:  base64.RawURLEncoding.EncodeToString(sealed),
		SealedKeyAlg:      protocol.SealedKeyAlg,
	}
	digest, err := cryptox.BundleDigest(bundle)
	if err != nil {
		return nil, err
	}
	bundle.DigestSHA256 = digest
	tracing.Emit(ctx, tracing.LevelInfo, "bundle.build.done",
		tracing.Str("cert_id", bundle.CertificateID),
		tracing.Int("version", int64(bundle.Version)),
		tracing.Int("names", int64(len(bundle.Names))),
	)
	return bundle, nil
}

type versionFiles struct {
	certPEM      []byte
	chainPEM     []byte
	fullchainPEM []byte
	privKeyEnc   []byte
	meta         versionMeta
}

type versionMeta struct {
	CertificateID     string           `json:"certificate_id"`
	Version           int              `json:"version"`
	PrimaryDomain     string           `json:"primary_domain"`
	Names             []string         `json:"names"`
	KeyType           protocol.KeyType `json:"key_type"`
	Issuer            string           `json:"issuer"`
	Serial            string           `json:"serial"`
	FingerprintSHA256 string           `json:"fingerprint_sha256"`
	NotBefore         time.Time        `json:"not_before"`
	NotAfter          time.Time        `json:"not_after"`
	IssuedAt          time.Time        `json:"issued_at"`
}

func (s *Service) writeVersion(certID string, version int, files versionFiles) (string, error) {
	certsRoot := filepath.Join(s.dataDir, "certs")
	parent := filepath.Join(certsRoot, certID)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("certrepo: create certificate directory: %w", err)
	}
	tmpRoot := filepath.Join(s.dataDir, "tmp")
	if err := os.MkdirAll(tmpRoot, 0o700); err != nil {
		return "", fmt.Errorf("certrepo: create tmp directory: %w", err)
	}
	tmpDir, err := os.MkdirTemp(tmpRoot, "build-")
	if err != nil {
		return "", fmt.Errorf("certrepo: create staging directory: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	metaJSON, err := json.MarshalIndent(files.meta, "", "  ")
	if err != nil {
		return "", fmt.Errorf("certrepo: marshal meta: %w", err)
	}
	metaJSON = append(metaJSON, '\n')
	entries := []struct {
		name string
		data []byte
		mode os.FileMode
	}{
		{"cert.pem", files.certPEM, 0o644},
		{"chain.pem", files.chainPEM, 0o644},
		{"fullchain.pem", files.fullchainPEM, 0o644},
		{"privkey.pem.enc", files.privKeyEnc, 0o600},
		{"meta.json", metaJSON, 0o644},
	}
	for _, entry := range entries {
		if err := writeFileSync(filepath.Join(tmpDir, entry.name), entry.data, entry.mode); err != nil {
			return "", err
		}
	}
	if err := syncDir(tmpDir); err != nil {
		return "", err
	}

	finalDir := filepath.Join(parent, fmt.Sprintf("%d", version))
	if _, err := os.Lstat(finalDir); err == nil {
		return "", fmt.Errorf("certrepo: version directory already exists: %s", finalDir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("certrepo: stat version directory: %w", err)
	}
	if err := os.Rename(tmpDir, finalDir); err != nil {
		return "", fmt.Errorf("certrepo: publish version directory: %w", err)
	}
	cleanup = false
	if err := syncDir(parent); err != nil {
		return "", err
	}
	if err := syncDir(certsRoot); err != nil {
		return "", err
	}
	return finalDir, nil
}

func writeFileSync(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("certrepo: create %s: %w", filepath.Base(path), err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("certrepo: write %s: %w", filepath.Base(path), err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("certrepo: sync %s: %w", filepath.Base(path), err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("certrepo: close %s: %w", filepath.Base(path), err)
	}
	return nil
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("certrepo: open directory %s: %w", path, err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("certrepo: sync directory %s: %w", path, err)
	}
	return nil
}

func normalizeNames(names []string) ([]string, error) {
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := normalizeName(raw)
		if name == "" {
			return nil, errors.New("certrepo: empty domain name")
		}
		if strings.Contains(name, "..") || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
			return nil, fmt.Errorf("certrepo: invalid domain %q", raw)
		}
		if strings.Contains(name, "*") {
			if !strings.HasPrefix(name, "*.") || strings.Count(name, "*") != 1 || strings.TrimPrefix(name, "*.") == "" {
				return nil, fmt.Errorf("certrepo: invalid wildcard %q", raw)
			}
		}
		if !isASCII(name) {
			ascii, err := idna.ToASCII(name)
			if err != nil {
				return nil, fmt.Errorf("certrepo: invalid domain %q: %v", raw, err)
			}
			name = normalizeName(ascii)
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil, errors.New("certrepo: no domain names requested")
	}
	return out, nil
}

func normalizeName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func validateKeyType(keyType protocol.KeyType, leaf *x509.Certificate) error {
	switch keyType {
	case protocol.KeyTypeECDSAP256:
		public, ok := leaf.PublicKey.(*ecdsa.PublicKey)
		if !ok || public.Curve != elliptic.P256() {
			return fmt.Errorf("certrepo: certificate key type is not ecdsa-p256")
		}
	case protocol.KeyTypeRSA2048:
		public, ok := leaf.PublicKey.(*rsa.PublicKey)
		if !ok || public.N.BitLen() != 2048 {
			return fmt.Errorf("certrepo: certificate key type is not rsa-2048")
		}
	case protocol.KeyTypeRSA4096:
		public, ok := leaf.PublicKey.(*rsa.PublicKey)
		if !ok || public.N.BitLen() != 4096 {
			return fmt.Errorf("certrepo: certificate key type is not rsa-4096")
		}
	default:
		return fmt.Errorf("certrepo: unsupported key type %q", keyType)
	}
	return nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func validateIssued(result *acme.IssueResult, names []string, now time.Time) (*x509.Certificate, []byte, error) {
	leaf, err := parseLeaf(result.CertPEM)
	if err != nil {
		return nil, nil, err
	}
	key, err := parsePrivateKey(result.PrivateKeyPEM)
	if err != nil {
		return nil, nil, err
	}
	if err := matchPrivateKey(key, leaf); err != nil {
		return nil, nil, err
	}
	if err := matchNames(leaf, names); err != nil {
		return nil, nil, err
	}
	if !leaf.NotAfter.After(now) {
		return nil, nil, fmt.Errorf("certrepo: certificate expired at %s", leaf.NotAfter.UTC())
	}
	if leaf.NotBefore.After(now.Add(nameValidationSkew)) {
		return nil, nil, fmt.Errorf("certrepo: certificate not valid before %s", leaf.NotBefore.UTC())
	}
	chainPEM := result.ChainPEM
	if len(chainPEM) > 0 {
		chainCerts, err := parseChain(chainPEM)
		if err != nil {
			return nil, nil, err
		}
		if err := leaf.CheckSignatureFrom(chainCerts[0]); err != nil {
			return nil, nil, fmt.Errorf("certrepo: leaf is not signed by chain issuer: %w", err)
		}
	}
	fullchain := result.FullchainPEM
	if len(fullchain) == 0 {
		fullchain = append(append([]byte(nil), result.CertPEM...), chainPEM...)
	}
	return leaf, fullchain, nil
}

func parseLeaf(certPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("certrepo: leaf is not a PEM certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("certrepo: parse leaf: %w", err)
	}
	return leaf, nil
}

func parseChain(chainPEM []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	rest := chainPEM
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = remaining
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("certrepo: parse chain: %w", err)
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, errors.New("certrepo: chain contains no certificates")
	}
	return certs, nil
}

func parsePrivateKey(privateKeyPEM []byte) (crypto.PrivateKey, error) {
	block, _ := pem.Decode(privateKeyPEM)
	if block == nil {
		return nil, errors.New("certrepo: private key is not PEM")
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	return nil, errors.New("certrepo: unsupported private key encoding")
}

func matchPrivateKey(privateKey crypto.PrivateKey, leaf *x509.Certificate) error {
	signer, ok := privateKey.(crypto.Signer)
	if !ok {
		return errors.New("certrepo: private key does not implement crypto.Signer")
	}
	keyDER, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return fmt.Errorf("certrepo: marshal private key public half: %w", err)
	}
	certDER, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil {
		return fmt.Errorf("certrepo: marshal certificate public key: %w", err)
	}
	if !bytes.Equal(keyDER, certDER) {
		return errors.New("certrepo: private key does not match leaf certificate")
	}
	return nil
}

func matchNames(leaf *x509.Certificate, requested []string) error {
	want := append([]string(nil), requested...)
	got := append([]string(nil), leaf.DNSNames...)
	for i := range got {
		got[i] = normalizeName(got[i])
	}
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(want, "\x00") != strings.Join(got, "\x00") {
		return fmt.Errorf("certrepo: SAN mismatch: requested %v, got %v", want, got)
	}
	return nil
}

func fingerprint(leaf *x509.Certificate) string {
	sum := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(sum[:])
}

func formatSerial(leaf *x509.Certificate) string {
	raw := leaf.SerialNumber.Bytes()
	if len(raw) == 0 {
		return "00"
	}
	parts := make([]string, len(raw))
	for i, b := range raw {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func randomHex(n int) string {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		// crypto/rand failing is fatal for certificate identifiers.
		panic(fmt.Sprintf("certrepo: rand: %v", err))
	}
	return hex.EncodeToString(raw)
}
