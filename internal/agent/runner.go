package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"time"

	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// Runner owns the agent sync loop.
type Runner struct {
	cfg       config.AgentConfig
	client    DistributionClient
	installer Installer
	hooks     HookRunner
	state     *StateStore
	keys      *Keys
	logger    *slog.Logger
	now       func() time.Time
}

// NewRunner constructs the agent sync loop.
func NewRunner(cfg config.AgentConfig, client DistributionClient, installer Installer, hooks HookRunner, state *StateStore) *Runner {
	return &Runner{
		cfg:       cfg,
		client:    client,
		installer: installer,
		hooks:     hooks,
		state:     state,
		logger:    slog.Default(),
		now:       time.Now,
	}
}

// SetKeys wires the agent's local key pair.
func (r *Runner) SetKeys(keys *Keys) {
	r.keys = keys
}

// SetLogger replaces the default logger.
func (r *Runner) SetLogger(logger *slog.Logger) {
	if logger != nil {
		r.logger = logger
	}
}

// SetClock is primarily useful for deterministic tests.
func (r *Runner) SetClock(now func() time.Time) {
	if now != nil {
		r.now = now
	}
}

const (
	failureRetryBase = 30 * time.Second
	failureRetryMax  = time.Hour
)

// Run syncs until the context is canceled, sleeping with jitter between passes.
// Successful passes wait check_interval; failures retry with capped exponential
// backoff so a flaky mobile network recovers without hammering the server.
func (r *Runner) Run(ctx context.Context) error {
	interval, err := time.ParseDuration(r.cfg.CheckInterval)
	if err != nil || interval <= 0 {
		return fmt.Errorf("agent: invalid check_interval %q", r.cfg.CheckInterval)
	}
	jitter, err := time.ParseDuration(r.cfg.Jitter)
	if err != nil || jitter < 0 {
		return fmt.Errorf("agent: invalid jitter %q", r.cfg.Jitter)
	}
	failures := 0
	for {
		if err := r.Sync(ctx); err != nil {
			failures++
			r.logger.Error("agent sync failed", "error", err, "consecutive_failures", failures)
		} else {
			failures = 0
			r.logger.Info("agent sync complete")
		}
		wait := interval
		if failures > 0 {
			wait = failureDelay(failures, interval)
		}
		if jitter > 0 {
			// #nosec G404 -- randomness is used only for retry and sync jitter
			wait += time.Duration(rand.Int63n(int64(jitter)))
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

// failureDelay returns 30s, 60s, 2m, 5m, 15m, then 1h, capped at the normal
// check interval so short-interval agents still retry promptly.
func failureDelay(failures int, interval time.Duration) time.Duration {
	delay := failureRetryBase
	for i := 1; i < failures && delay < failureRetryMax; i++ {
		delay *= 2
	}
	if delay > failureRetryMax {
		delay = failureRetryMax
	}
	if interval > 0 && delay > interval {
		delay = interval
	}
	return delay
}

// Once performs exactly one sync pass.
func (r *Runner) Once(ctx context.Context) error {
	return r.Sync(ctx)
}

// Sync performs one end-to-end pass: token refresh, list, fetch, install,
// reload, and report.
func (r *Runner) Sync(ctx context.Context) error {
	state, err := r.ensureAccess(ctx)
	if err != nil {
		return err
	}
	certs, err := r.listCertificates(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, cert := range certs {
		if err := r.syncCertificate(ctx, state, cert); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", cert.ID, err))
		}
	}
	if err := r.state.Save(state); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (r *Runner) ensureAccess(ctx context.Context) (*State, error) {
	state, err := r.state.Load()
	if err != nil {
		return nil, err
	}
	if state.AgentID == "" || state.RefreshToken == "" {
		return nil, fmt.Errorf("agent: not enrolled; run warden-agent enroll --token <enroll-token>")
	}
	if r.keys == nil || len(r.keys.Signing) == 0 {
		return nil, fmt.Errorf("agent: local signing key is not loaded")
	}
	now := r.now().UTC()
	if checker, ok := r.client.(AccessChecker); ok && checker.HasValidAccess(now) {
		return state, nil
	}
	resp, err := r.client.Refresh(ctx, state.RefreshToken)
	if err != nil {
		return nil, fmt.Errorf("agent: refresh token: %w", err)
	}
	state.RefreshToken = resp.RefreshToken
	state.AccessExpiry = resp.AccessExpiresAt
	state.ClockSkew = resp.ServerTime.Sub(now)
	if err := r.state.Save(state); err != nil {
		return nil, err
	}
	if setter, ok := r.client.(SessionSetter); ok {
		setter.SetSession(state.AgentID, resp.AccessToken, r.keys.Signing, resp.AccessExpiresAt)
	}
	return state, nil
}

func (r *Runner) listCertificates(ctx context.Context) ([]protocol.CertificateMeta, error) {
	if len(r.cfg.Manage) == 0 {
		return r.client.ListCertificates(ctx, "")
	}
	seen := map[string]protocol.CertificateMeta{}
	var ordered []protocol.CertificateMeta
	for _, domain := range r.cfg.Manage {
		certs, err := r.client.ListCertificates(ctx, domain)
		if err != nil {
			return nil, err
		}
		for _, cert := range certs {
			if _, ok := seen[cert.ID]; ok {
				continue
			}
			seen[cert.ID] = cert
			ordered = append(ordered, cert)
		}
	}
	return ordered, nil
}

func (r *Runner) syncCertificate(ctx context.Context, state *State, cert protocol.CertificateMeta) error {
	now := r.now().UTC()
	prior, installed := state.Certificates[cert.ID]
	etag := ""
	if installed {
		etag = prior.BundleETag
	}
	bundle, etag, err := r.client.FetchBundle(ctx, cert.ID, etag)
	if errors.Is(err, ErrNotModified) {
		r.logger.Debug("certificate unchanged", "certificate_id", cert.ID, "version", prior.Version)
		return nil
	}
	if err != nil {
		return err
	}
	plan, err := r.installer.Validate(ctx, bundle)
	if err != nil {
		return err
	}
	_, err = r.installer.Apply(ctx, bundle, plan)
	if err != nil {
		_ = r.client.Report(ctx, protocol.AgentReport{
			CertificateID:     cert.ID,
			Version:           bundle.Version,
			FingerprintSHA256: bundle.FingerprintSHA256,
			InstalledAt:       now,
			ReloadStatus:      protocol.ReloadFailed,
			ReloadError:       clip(err.Error(), 500),
		})
		return err
	}
	eventType := "issued"
	if installed {
		if prior.Version < bundle.Version {
			eventType = "renewed"
		} else {
			eventType = "changed"
		}
	}
	reloadStatus := protocol.ReloadOK
	reloadError := ""
	if r.hooks != nil {
		event := protocol.HookEvent{
			Type:          eventType,
			CertificateID: bundle.CertificateID,
			Names:         append([]string(nil), bundle.Names...),
			CertPath:      plan.CertPath,
			ChainPath:     plan.ChainPath,
			FullchainPath: plan.FullchainPath,
			KeyPath:       plan.KeyPath,
			Fingerprint:   bundle.FingerprintSHA256,
			NotAfter:      bundle.NotAfter.UTC(),
		}
		if err := r.hooks.Run(ctx, event); err != nil {
			reloadStatus = protocol.ReloadFailed
			reloadError = clip(err.Error(), 500)
			r.logger.Error("reload hook failed", "certificate_id", cert.ID, "error", err)
		}
	}
	report := protocol.AgentReport{
		CertificateID:     cert.ID,
		Version:           bundle.Version,
		FingerprintSHA256: bundle.FingerprintSHA256,
		InstalledAt:       now,
		ReloadStatus:      reloadStatus,
		ReloadError:       reloadError,
	}
	reportErr := r.client.Report(ctx, report)
	state.Certificates[cert.ID] = CertState{
		Version:     bundle.Version,
		Fingerprint: bundle.FingerprintSHA256,
		BundleETag:  etag,
		InstalledAt: now,
		ReloadOK:    reloadStatus == protocol.ReloadOK,
	}
	if saveErr := r.state.Save(state); saveErr != nil {
		r.logger.Error("save agent state", "error", saveErr)
	}
	r.requestRenewalIfNeeded(ctx, bundle)
	var errs []error
	if reloadStatus != protocol.ReloadOK {
		errs = append(errs, fmt.Errorf("reload hook: %s", reloadError))
	}
	if reportErr != nil {
		errs = append(errs, fmt.Errorf("report: %w", reportErr))
	}
	return errors.Join(errs...)
}

func (r *Runner) requestRenewalIfNeeded(ctx context.Context, bundle *protocol.Bundle) {
	if r.cfg.RenewBefore == "" {
		return
	}
	renewBefore, err := time.ParseDuration(r.cfg.RenewBefore)
	if err != nil || renewBefore <= 0 {
		return
	}
	remaining := bundle.NotAfter.Sub(r.now().UTC())
	if remaining > renewBefore {
		return
	}
	daysLeft := int(remaining.Hours() / 24)
	if daysLeft < 0 {
		daysLeft = 0
	}
	if err := r.client.RequestRenewal(ctx, bundle.CertificateID, daysLeft); err != nil {
		r.logger.Warn("renewal request was not scheduled", "certificate_id", bundle.CertificateID, "error", err)
	}
}

func clip(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
