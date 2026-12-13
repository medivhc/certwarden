package config

import (
	"context"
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

// Webhook builds the legacy single webhook configured by webhook_url. It
// returns (nil, nil) when no webhook URL is set. New configurations should use
// webhooks[] instead, which supports formats and event filters.
//
// The returned notifier owns a background worker and must be closed on
// shutdown.
func (c AlertsConfig) Webhook() (*alerts.Webhook, error) {
	if strings.TrimSpace(c.WebhookURL) == "" {
		return nil, nil
	}
	return c.newWebhook(WebhookConfig{Name: "default", URL: c.WebhookURL, Headers: c.Headers})
}

// webhookConfigs normalises the legacy webhook_url and the webhooks[] list into
// one representation. Mixing both is rejected so operators do not wonder which
// endpoint receives which event.
func (c AlertsConfig) webhookConfigs() ([]WebhookConfig, error) {
	if len(c.Webhooks) > 0 {
		if strings.TrimSpace(c.WebhookURL) != "" {
			return nil, fmt.Errorf("config: alerts.webhook_url and alerts.webhooks are mutually exclusive")
		}
		configs := make([]WebhookConfig, 0, len(c.Webhooks))
		for i, webhook := range c.Webhooks {
			webhook.Name = strings.TrimSpace(webhook.Name)
			if webhook.Name == "" {
				webhook.Name = fmt.Sprintf("webhook-%d", i+1)
			}
			configs = append(configs, webhook)
		}
		return configs, nil
	}
	if strings.TrimSpace(c.WebhookURL) == "" {
		return nil, nil
	}
	return []WebhookConfig{{Name: "default", URL: c.WebhookURL, Headers: c.Headers, Format: alerts.FormatJSON}}, nil
}

func (c AlertsConfig) newWebhook(webhook WebhookConfig) (*alerts.Webhook, error) {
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
		URL:         webhook.URL,
		MinInterval: minInterval,
		Timeout:     timeout,
		MaxRetries:  maxRetries,
		QueueSize:   queueSize,
		Headers:     webhook.Headers,
		Format:      webhook.Format,
		Events:      webhook.Events,
	})
}

func (c AlertsConfig) webhookChannels() ([]alerts.Channel, error) {
	configs, err := c.webhookConfigs()
	if err != nil {
		return nil, err
	}
	channels := make([]alerts.Channel, 0, len(configs))
	for _, webhook := range configs {
		channel, err := c.newWebhook(webhook)
		if err != nil {
			for _, opened := range channels {
				_ = opened.Close(context.Background())
			}
			return nil, fmt.Errorf("config: alerts webhook %s: %w", webhook.Name, err)
		}
		channels = append(channels, channel)
	}
	return channels, nil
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

// RepeatIntervalDuration returns how often unacknowledged firing alerts are
// re-notified. Zero disables periodic repeats.
func (c AlertsConfig) RepeatIntervalDuration() (time.Duration, error) {
	return parseOptionalDuration("alerts.repeat_interval", c.RepeatInterval, 0)
}

// ThrottleIntervalDuration returns the notification budget window.
func (c AlertsConfig) ThrottleIntervalDuration() (time.Duration, error) {
	return parseOptionalDuration("alerts.throttle_interval", c.ThrottleInterval, time.Minute)
}

// RetentionDuration returns how long resolved alerts are kept.
func (c AlertsConfig) RetentionDuration() (time.Duration, error) {
	value, err := parseOptionalDuration("alerts.retention", c.Retention, 7*24*time.Hour)
	if err != nil {
		return 0, err
	}
	if value == 0 {
		return 7 * 24 * time.Hour, nil
	}
	return value, nil
}

// Templates compiles the optional title/message templates.
func (c AlertsConfig) Templates() (*alerts.Templates, error) {
	templates, err := alerts.ParseTemplates(c.TitleTemplate, c.MessageTemplate)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return templates, nil
}

// LifecycleConfig builds the acknowledgement/silence/dedup/repeat settings
// consumed by alerts.NewLifecycle.
func (c AlertsConfig) LifecycleConfig() (alerts.LifecycleConfig, error) {
	dedup, err := c.MinIntervalDuration()
	if err != nil {
		return alerts.LifecycleConfig{}, err
	}
	repeat, err := c.RepeatIntervalDuration()
	if err != nil {
		return alerts.LifecycleConfig{}, err
	}
	throttle, err := c.ThrottleIntervalDuration()
	if err != nil {
		return alerts.LifecycleConfig{}, err
	}
	retention, err := c.RetentionDuration()
	if err != nil {
		return alerts.LifecycleConfig{}, err
	}
	templates, err := c.Templates()
	if err != nil {
		return alerts.LifecycleConfig{}, err
	}
	return alerts.LifecycleConfig{
		DedupInterval:    dedup,
		RepeatInterval:   repeat,
		ThrottleInterval: throttle,
		MaxPerInterval:   c.MaxPerInterval,
		Retention:        retention,
		Templates:        templates,
	}, nil
}

// Notifier builds every configured channel and returns a single fan-out
// notifier. It returns (nil, nil) when no channel is configured.
func (c AlertsConfig) Notifier() (alerts.Channel, error) {
	webhooks, err := c.webhookChannels()
	if err != nil {
		return nil, err
	}
	smtp, err := c.SMTP.Channel()
	if err != nil {
		for _, webhook := range webhooks {
			_ = webhook.Close(context.Background())
		}
		return nil, err
	}
	channels := make([]alerts.Channel, 0, len(webhooks)+1)
	channels = append(channels, webhooks...)
	if smtp != nil {
		channels = append(channels, smtp)
	}
	switch len(channels) {
	case 0:
		return nil, nil
	case 1:
		return channels[0], nil
	default:
		return alerts.NewFanout(channels...), nil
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
		// #nosec G304 -- path is an operator-configured or server-managed location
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
	webhooks, err := c.webhookConfigs()
	if err != nil {
		return err
	}
	names := make(map[string]struct{}, len(webhooks))
	for _, webhook := range webhooks {
		if _, ok := names[webhook.Name]; ok {
			return fmt.Errorf("config: alerts webhook name %q is duplicated", webhook.Name)
		}
		names[webhook.Name] = struct{}{}
		if err := validateWebhookURL(webhook.URL); err != nil {
			return fmt.Errorf("config: alerts webhook %s: %w", webhook.Name, err)
		}
		if _, err := alerts.NormalizeFormat(webhook.Format); err != nil {
			return fmt.Errorf("config: alerts webhook %s: %w", webhook.Name, err)
		}
	}
	if _, err := c.MinIntervalDuration(); err != nil {
		return err
	}
	if _, err := c.RepeatIntervalDuration(); err != nil {
		return err
	}
	if _, err := c.ThrottleIntervalDuration(); err != nil {
		return err
	}
	if _, err := c.RetentionDuration(); err != nil {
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
	if c.MaxPerInterval < 0 {
		return fmt.Errorf("config: alerts.max_per_interval must not be negative")
	}
	if _, err := c.AlertRules(); err != nil {
		return err
	}
	if _, err := c.Templates(); err != nil {
		return err
	}
	return c.SMTP.validate()
}

func validateWebhookURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("url is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("url %q is not an absolute http(s) URL", raw)
	}
	return nil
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
