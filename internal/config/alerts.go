package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

// MinIntervalDuration returns the effective alert deduplication window shared
// by the webhook and alert trace events. The documented default is one hour;
// an explicit zero disables suppression.
func (c AlertsConfig) MinIntervalDuration() (time.Duration, error) {
	return parseOptionalDuration("alerts.min_interval", c.MinInterval, time.Hour)
}

// Webhook builds the configured webhook notifier. It returns (nil, nil) when no
// webhook URL is set, which leaves the webhook channel disabled.
//
// The returned notifier owns a background worker and must be closed on
// shutdown.
func (c AlertsConfig) Webhook() (*alerts.Webhook, error) {
	if strings.TrimSpace(c.WebhookURL) == "" {
		return nil, nil
	}
	minInterval, err := c.MinIntervalDuration()
	if err != nil {
		return nil, err
	}
	timeout, err := parseOptionalDuration("alerts.timeout", c.Timeout, 10*time.Second)
	if err != nil {
		return nil, err
	}
	maxRetries := c.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}
	queueSize := c.QueueSize
	if queueSize <= 0 {
		queueSize = 128
	}
	return alerts.NewWebhook(alerts.Config{
		URL:         c.WebhookURL,
		MinInterval: minInterval,
		Timeout:     timeout,
		MaxRetries:  maxRetries,
		QueueSize:   queueSize,
		Headers:     c.Headers,
	})
}

// AlertRules returns the effective expiry rule ladder. A rules_file takes
// precedence over inline rules; when neither is set the documented defaults
// apply. Supplying both is rejected so operators cannot silently shadow a
// reviewed file with stale inline values.
func (c AlertsConfig) AlertRules() ([]alerts.Rule, error) {
	file := strings.TrimSpace(c.RulesFile)
	if file != "" && len(c.Rules) > 0 {
		return nil, fmt.Errorf("config: alerts.rules_file and alerts.rules are mutually exclusive")
	}
	if file != "" {
		rules, err := alerts.LoadRulesFile(file)
		if err != nil {
			return nil, fmt.Errorf("config: alerts.rules_file: %w", err)
		}
		return rules, nil
	}
	if len(c.Rules) > 0 {
		if err := alerts.ValidateRules(c.Rules); err != nil {
			return nil, fmt.Errorf("config: alerts.rules: %w", err)
		}
		return append([]alerts.Rule(nil), c.Rules...), nil
	}
	return alerts.DefaultRules(), nil
}

// Notifier builds every configured channel and returns a single fan-out
// notifier. It returns (nil, nil) when no channel is configured.
func (c AlertsConfig) Notifier() (alerts.Channel, error) {
	webhook, err := c.Webhook()
	if err != nil {
		return nil, err
	}
	smtp, err := c.SMTP.Channel()
	if err != nil {
		if webhook != nil {
			_ = webhook.Close(nil)
		}
		return nil, err
	}
	switch {
	case webhook == nil && smtp == nil:
		return nil, nil
	case webhook != nil && smtp == nil:
		return webhook, nil
	case webhook == nil && smtp != nil:
		return smtp, nil
	default:
		return alerts.NewFanout(webhook, smtp), nil
	}
}

// Channel builds the SMTP channel. It returns (nil, nil) when SMTP is not
// enabled and no host is configured.
func (s SMTPConfig) Channel() (alerts.Channel, error) {
	if !s.Enabled && strings.TrimSpace(s.Host) == "" {
		return nil, nil
	}
	if !s.Enabled {
		return nil, fmt.Errorf("config: alerts.smtp.enabled must be true when alerts.smtp.host is set")
	}
	if strings.TrimSpace(s.Host) == "" {
		return nil, fmt.Errorf("config: alerts.smtp.host is required when alerts.smtp.enabled is true")
	}
	password, err := s.password()
	if err != nil {
		return nil, err
	}
	timeout, err := parseOptionalDuration("alerts.smtp.timeout", s.Timeout, 10*time.Second)
	if err != nil {
		return nil, err
	}
	queueSize := s.QueueSize
	if queueSize <= 0 {
		queueSize = 128
	}
	channel, err := alerts.NewSMTP(alerts.SMTPConfig{
		Host:          s.Host,
		Port:          s.Port,
		Username:      strings.TrimSpace(s.Username),
		Password:      password,
		From:          strings.TrimSpace(s.From),
		To:            s.To,
		TLS:           s.TLS,
		SubjectPrefix: s.SubjectPrefix,
		Timeout:       timeout,
	})
	if err != nil {
		return nil, fmt.Errorf("config: alerts.smtp: %w", err)
	}
	return alerts.NewAsync(channel, queueSize, nil), nil
}

func (s SMTPConfig) password() (string, error) {
	file := strings.TrimSpace(s.PasswordFile)
	env := strings.TrimSpace(s.PasswordEnv)
	if file != "" && env != "" {
		return "", fmt.Errorf("config: alerts.smtp.password_file and alerts.smtp.password_env are mutually exclusive")
	}
	switch {
	case file != "":
		raw, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("config: alerts.smtp.password_file: %w", err)
		}
		return strings.TrimRight(string(raw), "\r\n"), nil
	case env != "":
		return os.Getenv(env), nil
	default:
		return "", nil
	}
}

// Validate checks alert configuration without starting background workers.
func (c AlertsConfig) Validate() error {
	if raw := strings.TrimSpace(c.WebhookURL); raw != "" {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return fmt.Errorf("config: alerts.webhook_url %q is not an absolute http(s) URL", raw)
		}
	}
	if _, err := c.MinIntervalDuration(); err != nil {
		return err
	}
	if _, err := parseOptionalDuration("alerts.timeout", c.Timeout, 10*time.Second); err != nil {
		return err
	}
	if c.MaxRetries < 0 {
		return fmt.Errorf("config: alerts.max_retries must not be negative")
	}
	if c.QueueSize < 0 {
		return fmt.Errorf("config: alerts.queue_size must not be negative")
	}
	if _, err := c.AlertRules(); err != nil {
		return err
	}
	return c.SMTP.validate()
}

func (s SMTPConfig) validate() error {
	if !s.Enabled && strings.TrimSpace(s.Host) == "" {
		return nil
	}
	if !s.Enabled {
		return fmt.Errorf("config: alerts.smtp.enabled must be true when alerts.smtp.host is set")
	}
	if strings.TrimSpace(s.Host) == "" {
		return fmt.Errorf("config: alerts.smtp.host is required when alerts.smtp.enabled is true")
	}
	if s.Port < 0 || s.Port > 65535 {
		return fmt.Errorf("config: alerts.smtp.port %d is out of range", s.Port)
	}
	if strings.TrimSpace(s.From) == "" {
		return fmt.Errorf("config: alerts.smtp.from is required")
	}
	if len(s.To) == 0 {
		return fmt.Errorf("config: alerts.smtp.to requires at least one recipient")
	}
	switch strings.ToLower(strings.TrimSpace(s.TLS)) {
	case "", alerts.SMTPTLSStartTLS, alerts.SMTPTLSImplicit, alerts.SMTPTLSNone:
	default:
		return fmt.Errorf("config: alerts.smtp.tls must be starttls, implicit, or none")
	}
	if _, err := parseOptionalDuration("alerts.smtp.timeout", s.Timeout, 10*time.Second); err != nil {
		return err
	}
	if s.QueueSize < 0 {
		return fmt.Errorf("config: alerts.smtp.queue_size must not be negative")
	}
	if strings.TrimSpace(s.PasswordFile) != "" && strings.TrimSpace(s.PasswordEnv) != "" {
		return fmt.Errorf("config: alerts.smtp.password_file and alerts.smtp.password_env are mutually exclusive")
	}
	return nil
}

func parseOptionalDuration(name, value string, fallback time.Duration) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("config: %s: %w", name, err)
	}
	if parsed < 0 {
		return 0, fmt.Errorf("config: %s must not be negative", name)
	}
	return parsed, nil
}
