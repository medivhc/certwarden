package main

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/medivhc/certwarden/internal/agent"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func TestWireHooksHonorsHooksDisabled(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	hookCfg := config.HookConfig{
		Name:    "reload",
		Command: []string{"true"},
		On:      []string{"renewed"},
	}

	disabled := &config.AgentConfig{Hooks: []config.HookConfig{hookCfg}, HooksDisabled: true}
	if got := wireHooks(disabled, agent.NewInstaller(*disabled), logger); got != nil {
		t.Fatalf("wireHooks with hooks_disabled = %#v, want nil", got)
	}

	enabled := &config.AgentConfig{Hooks: []config.HookConfig{hookCfg}}
	runner := wireHooks(enabled, agent.NewInstaller(*enabled), logger)
	if runner == nil {
		t.Fatal("wireHooks with hooks enabled returned nil")
	}
	// Use a non-matching event so the assertion stays portable (no shell
	// commands are spawned on any host).
	if err := runner.Run(context.Background(), protocol.HookEvent{Type: "validate"}); err != nil {
		t.Fatalf("enabled hook runner failed: %v", err)
	}
}
