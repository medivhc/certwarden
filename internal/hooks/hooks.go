// Package hooks executes local, argv-only certificate lifecycle hooks.
package hooks

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// Runner executes configured hooks in declaration order.
type Runner struct {
	hooks  []config.HookConfig
	logger *slog.Logger
}

// NewRunner constructs a hook runner.
func NewRunner(hooks []config.HookConfig, logger *slog.Logger) *Runner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Runner{hooks: append([]config.HookConfig(nil), hooks...), logger: logger}
}

// Run executes every hook whose on list contains event.Type.
func (r *Runner) Run(ctx context.Context, event protocol.HookEvent) error {
	if r == nil || len(r.hooks) == 0 {
		return nil
	}
	for _, hook := range r.hooks {
		if !matches(hook.On, event.Type) {
			continue
		}
		if len(hook.Command) == 0 {
			return fmt.Errorf("hooks: %s has no command", hook.Name)
		}
		timeout := 30 * time.Second
		if hook.Timeout != "" {
			parsed, err := time.ParseDuration(hook.Timeout)
			if err != nil || parsed <= 0 {
				return fmt.Errorf("hooks: %s: invalid timeout %q", hook.Name, hook.Timeout)
			}
			timeout = parsed
		}
		hookCtx, cancel := context.WithTimeout(ctx, timeout)
		cmd := exec.CommandContext(hookCtx, hook.Command[0], hook.Command[1:]...)
		cmd.Env = append(os.Environ(), eventEnv(event)...)
		var stderr bytes.Buffer
		cmd.Stdout = &stderr
		cmd.Stderr = &stderr
		start := time.Now()
		err := cmd.Run()
		cancel()
		if hookCtx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("hooks: %s timed out after %s", hook.Name, timeout)
		}
		if err != nil {
			return fmt.Errorf("hooks: %s failed: %w: %s", hook.Name, err, strings.TrimSpace(stderr.String()))
		}
		r.logger.Info("hook completed", "hook", hook.Name, "event", event.Type, "duration_ms", time.Since(start).Milliseconds())
	}
	return nil
}

// RunEvent is an explicit alias used by callers that only need the event name.
func (r *Runner) RunEvent(ctx context.Context, eventType string, event protocol.HookEvent) error {
	event.Type = eventType
	return r.Run(ctx, event)
}

func matches(events []string, want string) bool {
	for _, event := range events {
		if event == want {
			return true
		}
	}
	return false
}

func eventEnv(event protocol.HookEvent) []string {
	env := []string{
		"CERTWARDEN_EVENT=" + event.Type,
		"CERTWARDEN_CERT_ID=" + event.CertificateID,
		"CERTWARDEN_DOMAINS=" + strings.Join(event.Names, ","),
		"CERTWARDEN_CERT_PATH=" + event.CertPath,
		"CERTWARDEN_CHAIN_PATH=" + event.ChainPath,
		"CERTWARDEN_FULLCHAIN_PATH=" + event.FullchainPath,
		"CERTWARDEN_KEY_PATH=" + event.KeyPath,
		"CERTWARDEN_FINGERPRINT=" + event.Fingerprint,
		"CERTWARDEN_NOT_AFTER=" + event.NotAfter.UTC().Format(time.RFC3339),
	}
	if event.Staging {
		env = append(env, "CERTWARDEN_STAGING=1")
	}
	return env
}
