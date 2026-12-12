package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/medivhc/certwarden/internal/agent"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/hooks"
	"github.com/medivhc/certwarden/internal/telemetry"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func runWithConfig(name string, args []string) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	configPath := fs.String("config", "/etc/certwarden/agent.yaml", "path to agent.yaml")
	token := fs.String("token", "", "one-time enrollment token (enroll only)")
	if err := fs.Parse(args); err != nil {
		return wrapUsage(err)
	}
	if fs.NArg() > 0 {
		return usageErr("%s: unexpected arguments: %v", name, fs.Args())
	}
	cfg, err := config.LoadAgent(*configPath)
	if err != nil {
		return err
	}
	switch name {
	case "enroll":
		return runEnroll(cfg, *token)
	case "run":
		return runLoop(cfg)
	case "once", "sync":
		return runOnce(cfg)
	case "doctor":
		return runDoctor(cfg)
	case "status":
		return runStatus(cfg)
	default:
		return usageErr("unknown command %q", name)
	}
}

func statePath(cfg *config.AgentConfig) string {
	return cfg.StateDir + "/state.json"
}

func runEnroll(cfg *config.AgentConfig, token string) error {
	if token == "" {
		token = os.Getenv("CERTWARDEN_ENROLL_TOKEN")
	}
	if token == "" {
		return usageErr("enroll: --token or CERTWARDEN_ENROLL_TOKEN is required")
	}
	keys, err := agent.LoadOrCreateKeys(cfg.StateDir)
	if err != nil {
		return err
	}
	signingPEM, err := keys.SigningPublicPEM()
	if err != nil {
		return err
	}
	encryptionKey, err := keys.EncryptionPublicKey()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := agent.NewClient(*cfg)
	resp, err := client.Enroll(ctx, protocol.EnrollRequest{
		EnrollToken:         token,
		Name:                cfg.AgentName,
		AgentVersion:        version,
		SigningPublicKey:    signingPEM,
		EncryptionPublicKey: encryptionKey,
	})
	if err != nil {
		return err
	}
	store := agent.NewStateStore(statePath(cfg))
	state, err := store.Load()
	if err != nil {
		return err
	}
	state.AgentID = resp.AgentID
	state.RefreshToken = resp.RefreshToken
	state.AccessExpiry = resp.AccessExpiresAt
	state.ClockSkew = resp.ServerTime.Sub(time.Now().UTC())
	if err := store.Save(state); err != nil {
		return err
	}
	fmt.Printf("enrolled agent %s (%s); next run: warden-agent run\n", resp.AgentID, cfg.AgentName)
	return nil
}

func runOnce(cfg *config.AgentConfig) error {
	runner, err := newRunner(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return runner.Once(ctx)
}

func runLoop(cfg *config.AgentConfig) error {
	runner, err := newRunner(cfg)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return runner.Run(ctx)
}

func newRunner(cfg *config.AgentConfig) (*agent.Runner, error) {
	keys, err := agent.LoadOrCreateKeys(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	logger := telemetry.NewLogger("info", "json")
	client := agent.NewClient(*cfg)
	installer := agent.NewInstallerWithKey(*cfg, keys.Encryption)
	hookRunner := hooks.NewRunner(cfg.Hooks, logger)
	installer.SetHooks(hookRunner)
	state := agent.NewStateStore(statePath(cfg))
	runner := agent.NewRunner(*cfg, client, installer, hookRunner, state)
	runner.SetKeys(keys)
	runner.SetLogger(logger)
	return runner, nil
}

func runStatus(cfg *config.AgentConfig) error {
	store := agent.NewStateStore(statePath(cfg))
	state, err := store.Load()
	if err != nil {
		return err
	}
	out := map[string]any{
		"agent_id":      state.AgentID,
		"enrolled":      state.AgentID != "" && state.RefreshToken != "",
		"access_expiry": state.AccessExpiry,
		"certificates":  state.Certificates,
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

func runDoctor(cfg *config.AgentConfig) error {
	doctor := agent.NewDoctor(*cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := doctor.Check(ctx); err != nil {
		return err
	}
	fmt.Printf("agent doctor: ok (server %s, output %s)\n", cfg.ServerURL, cfg.OutputDir)
	return nil
}
