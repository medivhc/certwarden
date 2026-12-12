// Package drill runs an offline end-to-end lifecycle check: initialize a data
// directory, issue a certificate through the certificate repository, renew it
// through the real renewal scheduler, back it up, restore the backup into a
// second directory, and verify the restored private keys and certificate
// chains.
//
// The drill uses a short-lived local CA instead of contacting a public ACME
// CA. It therefore exercises the same storage, encryption, renewal, backup,
// restore, and verification code paths as production without network access,
// DNS credentials, or rate limits.
package drill

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/backup"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/recovery"
	"github.com/medivhc/certwarden/internal/renewal"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/telemetry"
	"github.com/medivhc/certwarden/internal/tracing"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// DefaultDomain is the certificate name used when Options.Domain is empty. It
// is deliberately not a public name so a stray drill can never be mistaken for
// a production certificate.
const DefaultDomain = "drill.certwarden.internal"

var (
	initialValidity = 5 * 24 * time.Hour
	renewedValidity = 90 * 24 * time.Hour
	caValidity      = 10 * 365 * 24 * time.Hour
	renewBefore     = 30 * 24 * time.Hour
)

// Options controls one drill run.
type Options struct {
	// WorkDir is the directory that holds the data, backup, and restore
	// artifacts. Empty creates a temporary directory that is removed after a
	// successful run unless Keep is set.
	WorkDir string
	// Domain is the primary certificate name. Empty uses DefaultDomain.
	Domain string
	// Renewals is the number of forced renewal rounds to run after the initial
	// issue. Zero or negative means one round. Each round advances the
	// certificate by one immutable version, which makes the option useful for
	// rotation drills.
	Renewals int
	// Keep preserves an automatically created work directory.
	Keep bool
	// OnStep, when set, is called after each lifecycle step finishes. It is
	// used by the CLI to stream progress without changing the JSON report.
	OnStep func(Step)
	// Logger receives scheduler diagnostics. Nil discards them.
	Logger *slog.Logger
}

// Step is one completed drill phase.
type Step struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	Detail     string `json:"detail,omitempty"`
}

// Report is the machine-readable drill result.
type Report struct {
	OK              bool      `json:"ok"`
	WorkDir         string    `json:"work_dir"`
	DataDir         string    `json:"data_dir"`
	RestoreDir      string    `json:"restore_dir"`
	BackupPath      string    `json:"backup_path"`
	MasterKeyPath   string    `json:"master_key_path"`
	Domain          string    `json:"domain"`
	CertificateID   string    `json:"certificate_id,omitempty"`
	InitialVersion  int       `json:"initial_version,omitempty"`
	RenewedVersion  int       `json:"renewed_version,omitempty"`
	Renewals        int       `json:"renewals,omitempty"`
	InitialNotAfter time.Time `json:"initial_not_after,omitempty"`
	RenewedNotAfter time.Time `json:"renewed_not_after,omitempty"`
	// SimulatedAt is the scheduler clock used by the final renewal round.
	// RenewedDueAt is when the final certificate next becomes due.
	SimulatedAt          time.Time `json:"simulated_at,omitempty"`
	RenewedDueAt         time.Time `json:"renewed_due_at,omitempty"`
	RenewBeforeHours     int       `json:"renew_before_hours,omitempty"`
	BackupFiles          int       `json:"backup_files,omitempty"`
	RestoredFiles        int       `json:"restored_files,omitempty"`
	RestoredCertificates int       `json:"restored_certificates,omitempty"`
	Kept                 bool      `json:"kept"`
	DurationMS           int64     `json:"duration_ms"`
	Steps                []Step    `json:"steps"`
	Errors               []string  `json:"errors,omitempty"`
}

// Run executes the lifecycle. It returns a report even when a step fails; the
// returned error carries the failing step for the CLI exit code.
func Run(ctx context.Context, opts Options) (*Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now().UTC()
	domain := opts.Domain
	if domain == "" {
		domain = DefaultDomain
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	autoTemp := opts.WorkDir == ""
	workDir := opts.WorkDir
	var err error
	if autoTemp {
		workDir, err = os.MkdirTemp("", "certwarden-drill-*")
		if err != nil {
			return nil, fmt.Errorf("drill: create work directory: %w", err)
		}
	}
	workDir, err = filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("drill: resolve work directory: %w", err)
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return nil, fmt.Errorf("drill: create work directory %s: %w", workDir, err)
	}

	dataDir := filepath.Join(workDir, "data")
	restoreDir := filepath.Join(workDir, "restored")
	backupPath := filepath.Join(workDir, "certwarden-backup.tar.gz")
	keyPath := filepath.Join(workDir, "master.key")

	report := &Report{
		WorkDir:       workDir,
		DataDir:       dataDir,
		RestoreDir:    restoreDir,
		BackupPath:    backupPath,
		MasterKeyPath: keyPath,
		Domain:        domain,
		Kept:          true,
		Steps:         make([]Step, 0, 8),
	}
	defer func() {
		report.DurationMS = time.Since(started).Milliseconds()
		traceResult(report)
	}()
	step := func(name string, fn func() (string, error)) error {
		stepStarted := time.Now()
		detail, err := fn()
		entry := Step{Name: name, Status: "ok", DurationMS: time.Since(stepStarted).Milliseconds(), Detail: detail}
		if err != nil {
			entry.Status = "failed"
			entry.Detail = ""
			report.OK = false
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", name, err))
		}
		report.Steps = append(report.Steps, entry)
		if opts.OnStep != nil {
			opts.OnStep(entry)
		}
		return err
	}

	var master *cryptox.MasterKey
	if err := step("master-key", func() (string, error) {
		var err error
		master, err = ensureMasterKey(keyPath)
		return "", err
	}); err != nil {
		return report, fmt.Errorf("drill: %s: %w", "master-key", err)
	}

	var st *store.SQLiteStore
	defer func() {
		if st != nil {
			_ = st.Close()
		}
	}()
	if err := step("migrate", func() (string, error) {
		var err error
		st, err = store.Open(filepath.Join(dataDir, "certwarden.db"))
		if err != nil {
			return "", err
		}
		if err := st.Migrate(ctx); err != nil {
			return "", err
		}
		return "", os.MkdirAll(filepath.Join(dataDir, "token-signing"), 0o700)
	}); err != nil {
		return report, fmt.Errorf("drill: migrate: %w", err)
	}

	ca, err := newLocalCA()
	if err != nil {
		return report, fmt.Errorf("drill: create local CA: %w", err)
	}
	repo := certrepo.NewService(st, master, dataDir)
	names := []string{domain, "www." + domain}

	if err := step("issue", func() (string, error) {
		result, err := ca.issue(names, initialValidity)
		if err != nil {
			return "", err
		}
		cert, err := repo.SaveIssued(ctx, result, certrepo.IssueMeta{
			PrimaryDomain: domain,
			Names:         names,
			KeyType:       protocol.KeyTypeECDSAP256,
		})
		if err != nil {
			return "", err
		}
		report.CertificateID = cert.ID
		report.InitialVersion = cert.CurrentVersion
		report.InitialNotAfter = cert.NotAfter.UTC()
		return fmt.Sprintf("%s v%d", cert.ID, cert.CurrentVersion), nil
	}); err != nil {
		return report, fmt.Errorf("drill: issue: %w", err)
	}

	metrics := telemetry.NewMetrics()
	renewals := opts.Renewals
	if renewals <= 0 {
		renewals = 1
	}
	if err := step("renew", func() (string, error) {
		var simulated time.Time
		issuer := &localIssuer{
			ca:       ca,
			validity: renewedValidity,
			now:      func() time.Time { return simulated },
		}
		scheduler := renewal.NewSchedulerWithOptions(st, issuer, renewal.Options{
			Before:  renewBefore,
			Saver:   repo,
			GC:      repo,
			Metrics: metrics,
			Logger:  logger,
		})
		// Each round simulates the clock moving past the next renewal window.
		// The scheduler only renews certificates that are actually due at the
		// simulated time, and the issuer backdates the replacement to that same
		// clock so the drill never "rotates" into an already-expired cert.
		base := time.Now().UTC()
		for i := 1; i <= renewals; i++ {
			now := base.Add(time.Duration(i) * 61 * 24 * time.Hour)
			simulated = now
			scheduler.SetClock(func() time.Time { return now })
			before, err := st.GetCertificate(ctx, report.CertificateID)
			if err != nil {
				return "", err
			}
			due := before.NotAfter.Add(-renewBefore)
			if now.Before(due) {
				return "", fmt.Errorf("round %d: simulated time %s is before renewal window (due %s)", i, now.Format(time.RFC3339), due.Format(time.RFC3339))
			}
			if err := scheduler.Tick(ctx, now); err != nil {
				return "", fmt.Errorf("round %d: %w", i, err)
			}
			if err := scheduler.ProcessDue(ctx, now); err != nil {
				return "", fmt.Errorf("round %d: %w", i, err)
			}
			cert, err := st.GetCertificate(ctx, report.CertificateID)
			if err != nil {
				return "", err
			}
			want := report.InitialVersion + i
			if cert.CurrentVersion != want {
				return "", fmt.Errorf("round %d: current version is %d, want %d", i, cert.CurrentVersion, want)
			}
			if !now.Before(cert.NotAfter) {
				return "", fmt.Errorf("round %d: renewed certificate expired at simulated time %s (NotAfter %s)", i, now.Format(time.RFC3339), cert.NotAfter.Format(time.RFC3339))
			}
			history, err := st.ListRenewals(ctx, cert.ID)
			if err != nil {
				return "", err
			}
			if len(history) < i || history[0].Status != model.RenewalSucceeded {
				return "", fmt.Errorf("round %d: renewal history is %+v, want a succeeded renewal", i, history)
			}
		}
		cert, err := st.GetCertificate(ctx, report.CertificateID)
		if err != nil {
			return "", err
		}
		report.Renewals = renewals
		report.RenewedVersion = cert.CurrentVersion
		report.RenewedNotAfter = cert.NotAfter.UTC()
		report.SimulatedAt = simulated
		report.RenewedDueAt = report.RenewedNotAfter.Add(-renewBefore)
		report.RenewBeforeHours = int(renewBefore / time.Hour)
		return fmt.Sprintf("%d -> %d (%d round(s), simulated %s)", report.InitialVersion, cert.CurrentVersion, renewals, simulated.Format(time.RFC3339)), nil
	}); err != nil {
		return report, fmt.Errorf("drill: renew: %w", err)
	}

	if err := step("metrics", func() (string, error) {
		metrics.ObserveCertificateExpiry(domain, time.Until(report.RenewedNotAfter).Seconds())
		text := metrics.Render()
		for _, want := range []string{
			`certwarden_renewals_total{result="succeeded"}`,
			fmt.Sprintf(`certwarden_certificate_expiry_seconds{domain=%q}`, domain),
		} {
			if !strings.Contains(text, want) {
				return "", fmt.Errorf("metrics exposition is missing %s", want)
			}
		}
		return "renewal and expiry series present", nil
	}); err != nil {
		return report, fmt.Errorf("drill: metrics: %w", err)
	}

	if err := step("backup", func() (string, error) {
		manifest, err := backup.Create(ctx, st, dataDir, backupPath)
		if err != nil {
			return "", err
		}
		report.BackupFiles = len(manifest.Files)
		return fmt.Sprintf("%d files", report.BackupFiles), nil
	}); err != nil {
		return report, fmt.Errorf("drill: backup: %w", err)
	}

	if err := step("restore", func() (string, error) {
		result, err := recovery.Restore(ctx, backupPath, restoreDir, recovery.RestoreOptions{Force: true})
		if err != nil {
			return "", err
		}
		report.RestoredFiles = result.Files
		return fmt.Sprintf("%d files", report.RestoredFiles), nil
	}); err != nil {
		return report, fmt.Errorf("drill: restore: %w", err)
	}

	if err := step("verify", func() (string, error) {
		verified, err := recovery.Verify(ctx, restoreDir, recovery.VerifyOptions{MasterKey: master})
		if err != nil {
			return "", err
		}
		if !verified.OK {
			return "", fmt.Errorf("restored state failed verification: %v", verified.Errors)
		}
		if len(verified.Certificates) < 1 {
			return "", fmt.Errorf("restored state contains no certificates")
		}
		report.RestoredCertificates = len(verified.Certificates)
		return fmt.Sprintf("%d certificate(s)", report.RestoredCertificates), nil
	}); err != nil {
		return report, fmt.Errorf("drill: verify: %w", err)
	}

	report.OK = len(report.Errors) == 0
	// Close SQLite before deleting the work directory. Windows keeps open files
	// locked, so the deferred close above would run too late for cleanup.
	if st != nil {
		_ = st.Close()
		st = nil
	}
	if autoTemp && !opts.Keep {
		if err := os.RemoveAll(workDir); err != nil {
			report.Kept = true
			report.Errors = append(report.Errors, fmt.Sprintf("cleanup: %v", err))
			report.OK = false
			return report, fmt.Errorf("drill: clean up work directory: %w", err)
		}
		report.Kept = false
	}
	return report, nil
}

// TraceEventDrillResult is the stable tracekit event emitted once per drill run.
const TraceEventDrillResult = "drill.result"

// traceResult records the final drill outcome as a tracekit event. It runs from
// the deferred finalizer so failed drills also produce evidence (ok=false)
// instead of disappearing into a CLI exit code.
func traceResult(report *Report) {
	if report == nil {
		return
	}
	level := tracing.LevelInfo
	if !report.OK {
		level = tracing.LevelError
	}
	// tracekit caps one event's KV at 256 bytes. This set is deliberately
	// minimal and stays within the budget: certificate identity, version
	// progression, expiry simulation clock, and duration. Full details remain
	// in the JSON/Markdown report.
	fields := []tracing.Field{tracing.Bool("ok", report.OK)}
	if report.CertificateID != "" {
		fields = append(fields, tracing.Str("certificate_id", report.CertificateID))
	}
	fields = append(fields,
		tracing.Int("initial_version", int64(report.InitialVersion)),
		tracing.Int("renewed_version", int64(report.RenewedVersion)),
		tracing.Int("renewals", int64(report.Renewals)),
	)
	if !report.InitialNotAfter.IsZero() {
		fields = append(fields, tracing.Str("initial_not_after", report.InitialNotAfter.UTC().Format(time.RFC3339)))
	}
	if !report.RenewedNotAfter.IsZero() {
		fields = append(fields, tracing.Str("renewed_not_after", report.RenewedNotAfter.UTC().Format(time.RFC3339)))
	}
	if !report.SimulatedAt.IsZero() {
		fields = append(fields, tracing.Str("simulated_at", report.SimulatedAt.UTC().Format(time.RFC3339)))
	}
	fields = append(fields, tracing.Int("duration_ms", report.DurationMS))
	tracing.Emit(context.Background(), level, TraceEventDrillResult, fields...)
}

func ensureMasterKey(path string) (*cryptox.MasterKey, error) {
	if _, err := os.Stat(path); err == nil {
		return cryptox.LoadMasterKey(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	raw := make([]byte, cryptox.MasterKeySize)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(raw) + "\n"
	if err := os.WriteFile(path, []byte(encoded), 0o600); err != nil {
		return nil, fmt.Errorf("write master key: %w", err)
	}
	return cryptox.LoadMasterKey(path)
}

// localCA is an ephemeral certificate authority used only by the drill.
type localCA struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
	pem  []byte
}

func newLocalCA() (*localCA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate CA key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "certwarden drill CA", Organization: []string{"certwarden drill"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(caValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse CA certificate: %w", err)
	}
	return &localCA{
		key:  key,
		cert: cert,
		pem:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}, nil
}

func (ca *localCA) issue(names []string, validity time.Duration) (*acme.IssueResult, error) {
	return ca.issueAt(names, validity, time.Now().UTC())
}

func (ca *localCA) issueAt(names []string, validity time.Duration, now time.Time) (*acme.IssueResult, error) {
	if len(names) == 0 {
		return nil, errors.New("no names supplied")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate leaf key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	now = now.UTC()
	// A simulated renewal is issued in the future, but certrepo (correctly)
	// rejects certificates whose NotBefore is after the real clock. Backdate
	// only the lower bound so the drill can still store the new version; the
	// simulated clock must remain before NotAfter for the rotation to count.
	notBefore := now.Add(-5 * time.Minute)
	if realNow := time.Now().UTC(); notBefore.After(realNow) {
		notBefore = realNow.Add(-5 * time.Minute)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0]},
		DNSNames:              append([]string(nil), names...),
		NotBefore:             notBefore,
		NotAfter:              now.Add(validity),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return nil, fmt.Errorf("create leaf certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("marshal leaf key: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	fullchain := append(append([]byte(nil), certPEM...), ca.pem...)
	return &acme.IssueResult{
		CertPEM:       certPEM,
		ChainPEM:      ca.pem,
		FullchainPEM:  fullchain,
		PrivateKeyPEM: keyPEM,
		Serial:        serial.Text(16),
		NotBefore:     template.NotBefore,
		NotAfter:      template.NotAfter,
	}, nil
}

type localIssuer struct {
	ca       *localCA
	validity time.Duration
	now      func() time.Time
}

func (i *localIssuer) Issue(_ context.Context, req acme.IssueRequest) (*acme.IssueResult, error) {
	now := time.Now().UTC()
	if i.now != nil {
		now = i.now().UTC()
	}
	return i.ca.issueAt(req.Names, i.validity, now)
}

func (i *localIssuer) Revoke(context.Context, *model.Certificate, acme.RevocationReason) error {
	return nil
}

func randomSerial() (*big.Int, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, fmt.Errorf("generate serial: %w", err)
	}
	return serial, nil
}
