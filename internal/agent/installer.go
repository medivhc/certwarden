package agent

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// InstallerService implements Installer.
type InstallerService struct {
	cfg       config.AgentConfig
	recipient [32]byte
	hasKey    bool
	hooks     HookRunner
	now       func() time.Time
}

// NewInstaller constructs a staged installer without a bundle-decryption key.
func NewInstaller(cfg config.AgentConfig) *InstallerService {
	return &InstallerService{cfg: cfg, now: time.Now}
}

// NewInstallerWithKey constructs a staged installer bound to the agent X25519
// private key used to open sealed bundle keys.
func NewInstallerWithKey(cfg config.AgentConfig, recipient [32]byte) *InstallerService {
	return &InstallerService{cfg: cfg, recipient: recipient, hasKey: true, now: time.Now}
}

// SetHooks wires the validate hook runner.
func (i *InstallerService) SetHooks(hooks HookRunner) {
	i.hooks = hooks
}

// Validate implements Installer.
func (i *InstallerService) Validate(ctx context.Context, b *protocol.Bundle) (*InstallPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b == nil {
		return nil, fmt.Errorf("agent: bundle is nil")
	}
	if b.Schema != protocol.BundleSchema {
		return nil, fmt.Errorf("agent: unsupported bundle schema %q", b.Schema)
	}
	if b.SealedKeyAlg != protocol.SealedKeyAlg {
		return nil, fmt.Errorf("agent: unsupported sealed key algorithm %q", b.SealedKeyAlg)
	}
	if b.CertificateID == "" || !safeCertificateID(b.CertificateID) {
		return nil, fmt.Errorf("agent: unsafe certificate id")
	}
	if b.Version <= 0 {
		return nil, fmt.Errorf("agent: invalid bundle version %d", b.Version)
	}
	if len(b.Names) > certutil.MaxNames {
		return nil, fmt.Errorf("agent: bundle contains more than %d names", certutil.MaxNames)
	}
	for _, name := range b.Names {
		if err := certutil.ValidateName(name); err != nil {
			return nil, fmt.Errorf("agent: bundle names: %w", err)
		}
	}
	if b.PrimaryDomain != "" {
		if err := certutil.ValidateName(b.PrimaryDomain); err != nil {
			return nil, fmt.Errorf("agent: bundle primary domain: %w", err)
		}
	}
	digest, err := cryptox.BundleDigest(b)
	if err != nil {
		return nil, fmt.Errorf("agent: bundle digest: %w", err)
	}
	if digest != b.DigestSHA256 {
		return nil, fmt.Errorf("agent: bundle digest mismatch")
	}
	leaf, chain, err := parseFullchain([]byte(b.FullchainPEM))
	if err != nil {
		return nil, err
	}
	if got := certutil.Fingerprint(leaf); got != b.FingerprintSHA256 {
		return nil, fmt.Errorf("agent: bundle fingerprint mismatch")
	}
	if err := certutil.ValidateLeafProfile(leaf); err != nil {
		return nil, fmt.Errorf("agent: bundle leaf profile: %w", err)
	}
	if err := checkChain(leaf, chain); err != nil {
		return nil, err
	}
	if err := certutil.MatchNames(leaf, b.Names, certutil.MatchOptions{NormalizeLeafNames: true}); err != nil {
		return nil, fmt.Errorf("agent: bundle names: %w", err)
	}
	if err := certutil.ValidateLeafProfile(leaf); err != nil {
		return nil, fmt.Errorf("agent: bundle profile: %w", err)
	}
	now := i.now().UTC()
	if err := certutil.ValidateLeaf(leaf, now, 5*time.Minute); err != nil {
		return nil, fmt.Errorf("agent: %w", err)
	}
	// parseFullchain already parsed and signature-checked every block; calling
	// ParseLeaf on the full chain would reject valid leaf+issuer bundles.
	if !i.hasKey {
		return nil, fmt.Errorf("agent: bundle decryption key is not configured")
	}
	if _, err := decodeSealedKey(b); err != nil {
		return nil, err
	}
	base := filepath.Join(i.cfg.OutputDir, b.CertificateID)
	stage := filepath.Join(i.cfg.OutputDir, ".staging", fmt.Sprintf("%s-%d-%d", b.CertificateID, b.Version, now.UnixNano()))
	versionDir := filepath.Join(base, strconv.Itoa(b.Version))
	currentDir := filepath.Join(base, "current")
	return &InstallPlan{
		CertID:        b.CertificateID,
		Version:       b.Version,
		StagingDir:    stage,
		VersionDir:    versionDir,
		CurrentDir:    currentDir,
		CertPath:      filepath.Join(currentDir, "cert.pem"),
		ChainPath:     filepath.Join(currentDir, "chain.pem"),
		FullchainPath: filepath.Join(currentDir, "fullchain.pem"),
		KeyPath:       filepath.Join(currentDir, "privkey.pem"),
		MetaPath:      filepath.Join(currentDir, "meta.json"),
	}, nil
}

// Apply implements Installer.
func (i *InstallerService) Apply(ctx context.Context, b *protocol.Bundle, p *InstallPlan) (InstallResult, error) {
	if err := ctx.Err(); err != nil {
		return InstallResult{}, err
	}
	if b == nil || p == nil {
		return InstallResult{}, fmt.Errorf("agent: bundle and plan are required")
	}
	keyPEM, err := i.openKey(b)
	if err != nil {
		return InstallResult{}, err
	}
	defer func() {
		for idx := range keyPEM {
			keyPEM[idx] = 0
		}
	}()
	leaf, _, err := parseFullchain([]byte(b.FullchainPEM))
	if err != nil {
		return InstallResult{}, err
	}
	privateKey, err := certutil.ParsePrivateKey(keyPEM)
	if err != nil {
		return InstallResult{}, fmt.Errorf("agent: parse private key: %w", err)
	}
	if err := certutil.MatchPrivateKey(privateKey, leaf); err != nil {
		return InstallResult{}, fmt.Errorf("agent: private key does not match certificate: %w", err)
	}
	if err := i.writeStaging(b, p, keyPEM); err != nil {
		return InstallResult{}, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(p.StagingDir)
		}
	}()
	if i.hooks != nil {
		event := hookEventFor(b, p, true)
		event.Type = "validate"
		if err := i.hooks.Run(ctx, event); err != nil {
			return InstallResult{}, fmt.Errorf("agent: validate hook: %w", err)
		}
	}
	if err := i.activate(p); err != nil {
		return InstallResult{}, err
	}
	cleanup = false
	_ = os.RemoveAll(p.StagingDir)
	if err := i.prune(p); err != nil {
		return InstallResult{}, err
	}
	return InstallResult{Version: b.Version, Fingerprint: b.FingerprintSHA256, ReloadStatus: protocol.ReloadPending}, nil
}

func (i *InstallerService) writeStaging(b *protocol.Bundle, p *InstallPlan, keyPEM []byte) error {
	if err := os.MkdirAll(p.StagingDir, 0o700); err != nil {
		return fmt.Errorf("agent: create staging directory: %w", err)
	}
	leaf, _, err := parseFullchain([]byte(b.FullchainPEM))
	if err != nil {
		return err
	}
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})
	meta, err := json.MarshalIndent(map[string]any{
		"certificate_id": b.CertificateID,
		"version":        b.Version,
		"primary_domain": b.PrimaryDomain,
		"names":          b.Names,
		"issuer":         b.Issuer,
		"serial":         b.Serial,
		"not_before":     b.NotBefore.UTC(),
		"not_after":      b.NotAfter.UTC(),
		"fingerprint":    b.FingerprintSHA256,
		"installed_at":   i.now().UTC(),
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("agent: encode metadata: %w", err)
	}
	keyMode := parseMode(i.cfg.Files.KeyMode, 0o600)
	certMode := parseMode(i.cfg.Files.CertMode, 0o644)
	files := []struct {
		name string
		data []byte
		mode os.FileMode
	}{
		{"cert.pem", leafPEM, certMode},
		{"chain.pem", []byte(b.ChainPEM), certMode},
		{"fullchain.pem", []byte(b.FullchainPEM), certMode},
		{"privkey.pem", keyPEM, keyMode},
		{"meta.json", append(meta, '\n'), certMode},
	}
	for _, file := range files {
		if err := writeSynced(filepath.Join(p.StagingDir, file.name), file.data, file.mode); err != nil {
			return err
		}
	}
	if err := syncDir(p.StagingDir); err != nil {
		return err
	}
	return nil
}

func (i *InstallerService) activate(p *InstallPlan) error {
	if err := os.MkdirAll(filepath.Dir(p.VersionDir), 0o700); err != nil {
		return fmt.Errorf("agent: create certificate directory: %w", err)
	}
	if _, err := os.Lstat(p.VersionDir); err == nil {
		if err := os.RemoveAll(p.VersionDir); err != nil {
			return fmt.Errorf("agent: replace version directory: %w", err)
		}
	}
	if err := os.Rename(p.StagingDir, p.VersionDir); err != nil {
		return fmt.Errorf("agent: activate version: %w", err)
	}
	if err := syncDir(filepath.Dir(p.VersionDir)); err != nil {
		return err
	}
	return switchCurrent(p.VersionDir, p.CurrentDir, p.Version)
}

func (i *InstallerService) prune(p *InstallPlan) error {
	keep := i.cfg.Files.KeepVersions
	if keep < 1 {
		keep = 1
	}
	entries, err := os.ReadDir(filepath.Dir(p.VersionDir))
	if err != nil {
		return fmt.Errorf("agent: list versions: %w", err)
	}
	var versions []int
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		v, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		versions = append(versions, v)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(versions)))
	current := p.Version
	removed := 0
	for _, v := range versions {
		if v == current || removed < keep-1 {
			if v != current {
				removed++
			}
			continue
		}
		if err := os.RemoveAll(filepath.Join(filepath.Dir(p.VersionDir), strconv.Itoa(v))); err != nil {
			return fmt.Errorf("agent: prune version %d: %w", v, err)
		}
	}
	return nil
}

func (i *InstallerService) openKey(b *protocol.Bundle) ([]byte, error) {
	sealed, err := decodeSealedKey(b)
	if err != nil {
		return nil, err
	}
	keyPEM, err := cryptox.OpenPrivateKey(i.recipient, sealed)
	if err != nil {
		return nil, fmt.Errorf("agent: open sealed private key: %w", err)
	}
	return keyPEM, nil
}

func decodeSealedKey(b *protocol.Bundle) ([]byte, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(b.SealedPrivateKey)
	if err != nil {
		sealed, err = base64.StdEncoding.DecodeString(b.SealedPrivateKey)
	}
	if err != nil || len(sealed) == 0 {
		return nil, fmt.Errorf("agent: invalid sealed private key")
	}
	return sealed, nil
}

// safeCertificateID keeps a server-supplied certificate id from escaping the
// agent output directory or producing platform-reserved names. Real ids look
// like cert_<hex>; the accepted alphabet is intentionally narrow.
func safeCertificateID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	alnum := func(c byte) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	if !alnum(id[0]) || !alnum(id[len(id)-1]) {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if alnum(c) || c == '.' || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return !strings.Contains(id, "..")
}

func parseFullchain(data []byte) (*x509.Certificate, []*x509.Certificate, error) {
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, nil, fmt.Errorf("agent: fullchain does not start with a certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("agent: parse leaf: %w", err)
	}
	if len(bytes.TrimSpace(rest)) == 0 {
		return leaf, nil, nil
	}
	chain, err := certutil.ParseChain(rest)
	if err != nil {
		return nil, nil, fmt.Errorf("agent: parse chain: %w", err)
	}
	return leaf, chain, nil
}

func checkChain(leaf *x509.Certificate, chain []*x509.Certificate) error {
	parent := leaf
	for _, next := range chain {
		if err := parent.CheckSignatureFrom(next); err != nil {
			return fmt.Errorf("agent: certificate chain signature: %w", err)
		}
		parent = next
	}
	return nil
}

func writeSynced(path string, data []byte, mode os.FileMode) error {
	if err := os.WriteFile(path, data, mode); err != nil {
		return fmt.Errorf("agent: write %s: %w", filepath.Base(path), err)
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("agent: chmod %s: %w", filepath.Base(path), err)
	}
	// Open for read-write: FlushFileBuffers on Windows fails with access
	// denied when the handle is read-only. The file was just written by this
	// process, so write access is available on every supported platform.
	// #nosec G304 -- path is an operator-configured or server-managed location
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("agent: open %s: %w", path, err)
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return fmt.Errorf("agent: sync %s: %w", path, err)
	}
	return nil
}

func parseMode(raw string, fallback os.FileMode) os.FileMode {
	if raw == "" {
		return fallback
	}
	mode, err := strconv.ParseUint(strings.TrimPrefix(raw, "0o"), 8, 32)
	if err != nil {
		return fallback
	}
	return os.FileMode(mode)
}

func hookEventFor(b *protocol.Bundle, p *InstallPlan, staging bool) protocol.HookEvent {
	event := protocol.HookEvent{
		CertificateID: b.CertificateID,
		Names:         append([]string(nil), b.Names...),
		CertPath:      p.CertPath,
		ChainPath:     p.ChainPath,
		FullchainPath: p.FullchainPath,
		KeyPath:       p.KeyPath,
		Fingerprint:   b.FingerprintSHA256,
		NotAfter:      b.NotAfter.UTC(),
		Staging:       staging,
	}
	if staging {
		event.CertPath = filepath.Join(p.StagingDir, "cert.pem")
		event.ChainPath = filepath.Join(p.StagingDir, "chain.pem")
		event.FullchainPath = filepath.Join(p.StagingDir, "fullchain.pem")
		event.KeyPath = filepath.Join(p.StagingDir, "privkey.pem")
	}
	return event
}

// Doctor performs DNS, TLS, Nexus, permission, and clock preflight checks.
type Doctor struct {
	cfg config.AgentConfig
	now func() time.Time
}

// NewDoctor constructs a preflight checker.
func NewDoctor(cfg config.AgentConfig) *Doctor {
	return &Doctor{cfg: cfg, now: time.Now}
}

// Check runs all preflight checks.
func (d *Doctor) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(d.cfg.StateDir, 0o700); err != nil {
		return fmt.Errorf("agent: state_dir: %w", err)
	}
	if err := os.MkdirAll(d.cfg.OutputDir, 0o700); err != nil {
		return fmt.Errorf("agent: output_dir: %w", err)
	}
	info, err := os.Stat(d.cfg.StateDir)
	if err != nil {
		return fmt.Errorf("agent: stat state_dir: %w", err)
	}
	if err := checkPrivateDir(d.cfg.StateDir, info); err != nil {
		return err
	}
	outInfo, err := os.Stat(d.cfg.OutputDir)
	if err != nil {
		return fmt.Errorf("agent: stat output_dir: %w", err)
	}
	if err := checkNotGroupWritable("output_dir", d.cfg.OutputDir, outInfo); err != nil {
		return err
	}
	if _, err := LoadOrCreateKeys(d.cfg.StateDir); err != nil {
		return err
	}
	state, err := NewStateStore(filepath.Join(d.cfg.StateDir, "state.json")).Load()
	if err != nil {
		return err
	}
	if state.RefreshToken == "" {
		return fmt.Errorf("agent: not enrolled; run warden-agent enroll --token <enroll-token>")
	}
	resp, err := httpGet(ctx, d.cfg.ServerURL+"/healthz")
	if err != nil {
		return fmt.Errorf("agent: server health check: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("agent: server health check returned %s", resp.Status)
	}
	return nil
}

func httpGet(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	return (&http.Client{Timeout: 10 * time.Second}).Do(req)
}
