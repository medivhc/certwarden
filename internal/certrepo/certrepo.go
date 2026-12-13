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
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/platform"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

const (
	nameValidationSkew = 5 * time.Minute
	// maxChainCertificates bounds the intermediate chain. Real TLS chains use
	// two or three certificates; a longer chain is either misordered or hostile.
	maxChainCertificates = 8
)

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
		Names:             append([]string{}, names...),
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
	parentCreated, err := ensureDir(parent)
	if err != nil {
		return "", fmt.Errorf("certrepo: create certificate directory: %w", err)
	}
	tmpRoot := filepath.Join(s.dataDir, "tmp")
	if _, err := ensureDir(tmpRoot); err != nil {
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
	// Write the files concurrently so their fsyncs can share one journal
	// commit. Each file is still individually fsynced before the directory is
	// published, preserving crash consistency.
	var wg sync.WaitGroup
	writeErrs := make(chan error, len(entries))
	for _, entry := range entries {
		entry := entry
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := writeFileSync(filepath.Join(tmpDir, entry.name), entry.data, entry.mode); err != nil {
				writeErrs <- err
			}
		}()
	}
	wg.Wait()
	close(writeErrs)
	if err := <-writeErrs; err != nil {
		return "", err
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
	// The certs root only changes when a certificate directory is created.
	// Skipping the redundant fsync on renewals removes one journal commit from
	// the hot path.
	if parentCreated {
		if err := syncDir(certsRoot); err != nil {
			return "", err
		}
	}
	return finalDir, nil
}

// ensureDir creates path when missing and reports whether it did. Unlike
// MkdirAll, the steady-state path is a single mkdir syscall that returns
// EEXIST, so renewals do not repeatedly walk and re-create the same parents.
func ensureDir(path string) (bool, error) {
	err := os.Mkdir(path, 0o700)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	err = os.Mkdir(path, 0o700)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	return false, err
}

func writeFileSync(path string, data []byte, mode os.FileMode) error {
	// #nosec G304 -- path is an operator-configured or server-managed location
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
	if err := platform.SyncDir(path); err != nil {
		return fmt.Errorf("certrepo: %w", err)
	}
	return nil
}

func normalizeNames(names []string) ([]string, error) {
	out, err := certutil.NormalizeNames(names)
	if err != nil {
		return nil, fmt.Errorf("certrepo: %w", err)
	}
	return out, nil
}

func normalizeName(name string) string {
	return certutil.NormalizeName(name)
}

func containsName(names []string, want string) bool {
	return certutil.ContainsName(names, want)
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

func validateIssued(result *acme.IssueResult, names []string, now time.Time) (*x509.Certificate, []byte, error) {
	if result == nil {
		return nil, nil, errors.New("certrepo: issue result is required")
	}
	leaf, err := parseLeaf(result.CertPEM)
	if err != nil {
		return nil, nil, err
	}
	if err := certutil.ValidateLeafProfile(leaf); err != nil {
		return nil, nil, fmt.Errorf("certrepo: %w", err)
	}
	if leaf.IsCA {
		return nil, nil, fmt.Errorf("certrepo: leaf certificate is a CA certificate: %w", certutil.ErrInvalid)
	}
	if len(leaf.ExtKeyUsage) > 0 && !hasServerAuth(leaf.ExtKeyUsage) {
		return nil, nil, fmt.Errorf("certrepo: leaf certificate is not valid for server authentication: %w", certutil.ErrInvalid)
	}
	if !leaf.NotAfter.After(leaf.NotBefore) {
		return nil, nil, fmt.Errorf("certrepo: certificate validity window is empty or inverted (%s to %s): %w", leaf.NotBefore.UTC(), leaf.NotAfter.UTC(), certutil.ErrInvalid)
	}
	if leaf.NotAfter.Sub(leaf.NotBefore) > certutil.MaxCertificateLifetime {
		return nil, nil, fmt.Errorf("certrepo: certificate lifetime %s exceeds %s: %w", leaf.NotAfter.Sub(leaf.NotBefore), certutil.MaxCertificateLifetime, certutil.ErrInvalid)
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
	if err := certutil.ValidateLeaf(leaf, now, nameValidationSkew); err != nil {
		return nil, nil, fmt.Errorf("certrepo: %w", err)
	}
	chainPEM := result.ChainPEM
	var chainCerts []*x509.Certificate
	if len(chainPEM) > 0 {
		var err error
		chainCerts, err = parseChain(chainPEM)
		if err != nil {
			return nil, nil, err
		}
		if len(chainCerts) > maxChainCertificates {
			return nil, nil, fmt.Errorf("certrepo: chain has %d certificates, limit is %d", len(chainCerts), maxChainCertificates)
		}
		// Walk the chain in the supplied order. CheckSignatureFrom also
		// enforces that each issuer is a CA with the certificate-signing key
		// usage, so an unrelated or misordered certificate is rejected here
		// instead of being stored and distributed.
		parent := leaf
		for _, issuer := range chainCerts {
			if err := parent.CheckSignatureFrom(issuer); err != nil {
				return nil, nil, fmt.Errorf("certrepo: invalid certificate chain at %q: %w", issuer.Subject.String(), err)
			}
			parent = issuer
		}
	}
	fullchain := result.FullchainPEM
	if len(fullchain) == 0 {
		fullchain = append(append([]byte(nil), result.CertPEM...), chainPEM...)
	} else {
		// The fullchain is stored and served to agents verbatim. It must carry
		// exactly the leaf and chain validated above; otherwise an issuer
		// result could smuggle a different certificate into deployment.
		fullchainCerts, err := parseChain(fullchain)
		if err != nil {
			return nil, nil, fmt.Errorf("certrepo: fullchain: %w", err)
		}
		if len(fullchainCerts) != 1+len(chainCerts) || !bytes.Equal(fullchainCerts[0].Raw, leaf.Raw) {
			return nil, nil, fmt.Errorf("certrepo: fullchain leaf mismatch: does not match the validated leaf and chain: %w", certutil.ErrInvalid)
		}
		for i, cert := range chainCerts {
			if !bytes.Equal(fullchainCerts[i+1].Raw, cert.Raw) {
				return nil, nil, fmt.Errorf("certrepo: fullchain entry %d does not match chain.pem: %w", i+1, certutil.ErrInvalid)
			}
		}
	}
	return leaf, fullchain, nil
}

func hasServerAuth(usages []x509.ExtKeyUsage) bool {
	for _, usage := range usages {
		if usage == x509.ExtKeyUsageServerAuth || usage == x509.ExtKeyUsageAny {
			return true
		}
	}
	return false
}

// validateFullchain ensures the distributed fullchain starts with the exact
// leaf being stored and carries the same intermediates as chain.pem. Callers
// that supply FullchainPEM can otherwise persist a bundle whose chain.pem and
// fullchain.pem disagree, which agents reject (or worse, serve verbatim).
func validateFullchain(leaf *x509.Certificate, chainCerts []*x509.Certificate, fullchainPEM []byte) error {
	certs, err := certutil.ParseChain(fullchainPEM)
	if err != nil {
		return fmt.Errorf("certrepo: fullchain: %w", err)
	}
	if !bytes.Equal(certs[0].Raw, leaf.Raw) {
		return fmt.Errorf("certrepo: fullchain does not start with the leaf certificate: %w", certutil.ErrInvalid)
	}
	if len(certs) < len(chainCerts)+1 {
		return fmt.Errorf("certrepo: fullchain is missing certificates from chain.pem: %w", certutil.ErrInvalid)
	}
	for i, chainCert := range chainCerts {
		if !bytes.Equal(certs[i+1].Raw, chainCert.Raw) {
			return fmt.Errorf("certrepo: fullchain does not match chain.pem: %w", certutil.ErrInvalid)
		}
	}
	return nil
}

func parseLeaf(certPEM []byte) (*x509.Certificate, error) {
	leaf, err := certutil.ParseLeaf(certPEM)
	if err != nil {
		return nil, fmt.Errorf("certrepo: %w", err)
	}
	return leaf, nil
}

func parseChain(chainPEM []byte) ([]*x509.Certificate, error) {
	certs, err := certutil.ParseChain(chainPEM)
	if err != nil {
		return nil, fmt.Errorf("certrepo: %w", err)
	}
	return certs, nil
}

func parsePrivateKey(privateKeyPEM []byte) (crypto.PrivateKey, error) {
	key, err := certutil.ParsePrivateKey(privateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("certrepo: %w", err)
	}
	return key, nil
}

func matchPrivateKey(privateKey crypto.PrivateKey, leaf *x509.Certificate) error {
	if err := certutil.MatchPrivateKey(privateKey, leaf); err != nil {
		return fmt.Errorf("certrepo: %w", err)
	}
	return nil
}

func matchNames(leaf *x509.Certificate, requested []string) error {
	if err := certutil.MatchNames(leaf, requested, certutil.MatchOptions{NormalizeLeafNames: true}); err != nil {
		return fmt.Errorf("certrepo: %w", err)
	}
	return nil
}

func fingerprint(leaf *x509.Certificate) string {
	return certutil.Fingerprint(leaf)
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
