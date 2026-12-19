package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/api"
	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/dashboard"
	"github.com/medivhc/certwarden/internal/distribution"
	"github.com/medivhc/certwarden/internal/health"
	"github.com/medivhc/certwarden/internal/inventory"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/telemetry"
)

// runServe starts the network distribution plane, the local admin socket, and
// (when acme.cas is configured) the real ACME order and renewal workers.
func runServeWithConfig(configPath, masterKeyPath string) error {
	cfg, err := config.LoadServer(configPath)
	if err != nil {
		return withHint(err, "check that --config points to a readable server.yaml and uses documented fields; see deploy/examples/server.yaml and docs/CLI.md")
	}
	logger := telemetry.NewLogger("info", "json")
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("serve: create data directory: %w", err)
	}
	dbPath := filepath.Join(cfg.DataDir, "certwarden.db")
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(context.Background()); err != nil {
		return err
	}
	path := masterKeyPath
	if path == "" {
		path = os.Getenv("CERTWARDEN_MASTER_KEY_FILE")
	}
	if path == "" {
		path = filepath.Join(cfg.DataDir, "master.key")
	}
	master, generated, err := loadOrCreateMasterKey(path)
	if err != nil {
		return err
	}
	if generated {
		logger.Warn("generated a new master key; back it up separately from the data directory", "path", path)
	}
	keyring, err := auth.LoadOrCreateKeyring(filepath.Join(cfg.DataDir, "token-signing"))
	if err != nil {
		return err
	}
	tokenTTL, err := config.ParseDuration(cfg.Distribution.TokenTTL, "distribution.token_ttl")
	if err != nil {
		return err
	}
	refreshTTL, err := config.ParseDuration(cfg.Distribution.RefreshTTL, "distribution.refresh_ttl")
	if err != nil {
		return err
	}
	enrollTTL, err := config.ParseDuration(cfg.Distribution.EnrollTTL, "distribution.enroll_ttl")
	if err != nil {
		return err
	}
	skew, err := config.ParseDuration(cfg.Distribution.RequestSignatureSkew, "distribution.request_signature_skew")
	if err != nil {
		return err
	}
	tokens := auth.NewService(st, keyring, tokenTTL, skew)
	repo := certrepo.NewService(st, master, cfg.DataDir)
	dist := distribution.New(st, repo, tokens, distribution.Options{
		RefreshTTL: refreshTTL,
	})
	metrics := telemetry.NewMetrics()
	notifier, err := cfg.Alerts.Notifier()
	if err != nil {
		return err
	}
	defer func() {
		if notifier == nil {
			return
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = notifier.Close(closeCtx)
	}()
	var alertNotifier alerts.Notifier
	if notifier != nil {
		lifecycleConfig, err := cfg.Alerts.LifecycleConfig()
		if err != nil {
			return err
		}
		lifecycle, err := alerts.NewLifecycle(st, notifier, lifecycleConfig)
		if err != nil {
			return err
		}
		alertNotifier = lifecycle
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	warning, err := config.ParseDuration(cfg.Dashboard.Thresholds.Warning, "dashboard.thresholds.warning")
	if err != nil {
		return err
	}
	critical, err := config.ParseDuration(cfg.Dashboard.Thresholds.Critical, "dashboard.thresholds.critical")
	if err != nil {
		return err
	}
	thresholds := dashboard.Thresholds{Warning: warning, Critical: critical}
	refreshInterval, err := config.ParseDuration(cfg.Dashboard.RefreshInterval, "dashboard.refresh_interval")
	if err != nil {
		return err
	}
	startCertificateInventory(ctx, st, metrics, logger, refreshInterval, thresholds)

	acmeRuntime, err := buildACMERuntime(ctx, cfg, st, repo, master, logger, metrics, alertNotifier)
	if err != nil {
		return withHint(err, "check acme.cas, acme.challenge, and dns.default_provider in server.yaml; see deploy/examples/server.yaml and docs/DEPLOY.md")
	}
	checker := health.NewChecker(
		health.StorePing(st),
		health.FileReadable("master_key", path, os.ReadFile),
		health.Check{
			Name:     "token_signing_key",
			Critical: true,
			Check: func(context.Context) error {
				if _, _, err := keyring.ActiveSigningKey(context.Background()); err != nil {
					return err
				}
				return nil
			},
		},
	)
	agentAPI := api.NewAgentAPI(tokens, dist, dist, dist)
	agentAPI.SetAgents(st, time.Now)
	agentAPI.SetMonitoring(checker, metrics)
	adminAPI := api.NewAdminAPI(st)
	adminAPI.SetTokens(tokens, enrollTTL)
	adminAPI.Version = version
	adminAPI.Started = time.Now().UTC()
	adminAPI.DataDir = cfg.DataDir
	adminAPI.BackupDir = cfg.BackupDir
	adminAPI.MasterKey = master
	if acmeRuntime != nil {
		adminAPI.Orders = acmeRuntime.orders
		adminAPI.Renewals = acmeRuntime.renewals
		adminAPI.Issuer = acmeRuntime.issuer
		adminAPI.DNSFactory = acmeRuntime.factory
	}
	if cfg.Dashboard.Enabled {
		publisher, err := dashboardPublisher(cfg.Dashboard.Publish)
		if err != nil {
			return err
		}
		service := dashboard.NewService(st)
		service.SetThresholds(thresholds.Warning, thresholds.Critical)
		service.SetRedactDomains(cfg.Dashboard.RedactDomains)
		interval := refreshInterval
		refresher := dashboard.NewRefresher(service, publisher)
		refresher.Metrics = metrics
		refresher.Logger = logger
		refresher.Interval = interval
		adminAPI.Dashboard = refresher
		go func() {
			logger.Info("dashboard publisher started",
				"refresh_interval", interval,
				"mode", cfg.Dashboard.Publish.Mode,
				"dir", cfg.Dashboard.Publish.Dir,
				"redact_domains", cfg.Dashboard.RedactDomains,
			)
			refresher.Run(ctx)
		}()
	}

	httpServer := &http.Server{
		Addr:              cfg.Listen,
		Handler:           agentAPI.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	if cfg.TLS.CertFile != "" {
		minVersion := uint16(tls.VersionTLS13)
		if cfg.TLS.MinVersion == "1.2" {
			minVersion = tls.VersionTLS12
		}
		httpServer.TLSConfig = &tls.Config{MinVersion: minVersion}
	}
	adminServer, adminListener, err := startAdminSocket(cfg.AdminSocket, adminAPI.Routes())
	if err != nil {
		return err
	}
	defer func() {
		_ = adminListener.Close()
		_ = os.Remove(cfg.AdminSocket)
	}()

	errCh := make(chan error, 4)
	go func() {
		logger.Info("agent API listening", "addr", cfg.Listen, "tls", cfg.TLS.CertFile != "", "data_dir", cfg.DataDir)
		var err error
		if cfg.TLS.CertFile != "" {
			err = httpServer.ListenAndServeTLS(cfg.TLS.CertFile, cfg.TLS.KeyFile)
		} else {
			err = httpServer.ListenAndServe()
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	go func() {
		logger.Info("admin socket listening", "path", cfg.AdminSocket)
		if err := adminServer.Serve(adminListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	if acmeRuntime != nil {
		go func() {
			logger.Info("renewal scheduler started",
				"check_interval", cfg.Renewal.CheckInterval,
				"challenge", cfg.ACME.Challenge,
				"account_id", acmeRuntime.defaultAccountID,
			)
			if err := acmeRuntime.renewals.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
		go func() {
			logger.Info("ACME order worker started",
				"check_interval", cfg.Renewal.CheckInterval,
				"challenge", cfg.ACME.Challenge,
			)
			if err := acmeRuntime.orders.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
	}

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down", "reason", ctx.Err())
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	_ = adminServer.Shutdown(shutdownCtx)
	return nil
}

// startCertificateInventory refreshes the certificate lifecycle counters and
// the dashboard-derived telemetry gauges. Both the dashboard page and /metrics
// use dashboard.Evaluate, so the same certificate is classified identically in
// both surfaces; the refresh interval follows dashboard.refresh_interval.
func startCertificateInventory(ctx context.Context, st *store.SQLiteStore, metrics *telemetry.Metrics, logger *slog.Logger, interval time.Duration, thresholds dashboard.Thresholds) {
	if interval <= 0 {
		interval = time.Minute
	}
	refresh := func() {
		queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		summary, err := inventory.Refresh(queryCtx, st, metrics, time.Now().UTC(), thresholds)
		if err != nil {
			logger.Warn("metrics: refresh certificate inventory failed", "error", err)
			return
		}
		logger.Debug("metrics: certificate inventory refreshed",
			"total", summary.Total,
			"expired", summary.States[dashboard.StateExpired],
			"drift", summary.Drift,
			"expiry_series", len(summary.Expiries),
			"agents_active", summary.Agents[string(model.AgentActive)],
			"agents_revoked", summary.Agents[string(model.AgentRevoked)],
			"agent_series", summary.AgentSeries,
			"alerts_firing", summary.Alerts[alerts.StatusFiring],
			"alert_silences", summary.Silences,
			"interval", interval,
		)
	}
	refresh()
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refresh()
			}
		}
	}()
}

func startAdminSocket(path string, handler http.Handler) (*http.Server, net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, fmt.Errorf("serve: create admin socket directory: %w", err)
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, nil, fmt.Errorf("serve: admin socket path %s already exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, nil, fmt.Errorf("serve: remove stale admin socket: %w", err)
		}
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, nil, fmt.Errorf("serve: listen admin socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, nil, fmt.Errorf("serve: chmod admin socket: %w", err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	return server, listener, nil
}

func loadOrCreateMasterKey(path string) (*cryptox.MasterKey, bool, error) {
	key, err := cryptox.LoadMasterKey(path)
	if err == nil {
		return key, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("serve: load master key: %w", err)
	}
	raw := make([]byte, cryptox.MasterKeySize)
	if _, err := rand.Read(raw); err != nil {
		return nil, false, fmt.Errorf("serve: generate master key: %w", err)
	}
	// #nosec G703 -- path is operator-configured or read from the server database
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, fmt.Errorf("serve: create master key directory: %w", err)
	}
	// #nosec G703 -- path is operator-configured or read from the server database
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return nil, false, fmt.Errorf("serve: write master key: %w", err)
	}
	key, err = cryptox.LoadMasterKey(path)
	if err != nil {
		return nil, false, fmt.Errorf("serve: reload master key: %w", err)
	}
	return key, true, nil
}
