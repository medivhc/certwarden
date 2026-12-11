package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

// Webhook builds the configured alert notifier. It returns (nil, nil) when no
// webhook URL is set, which leaves alerting disabled.
//
// The returned notifier owns a background worker and must be closed on
// shutdown.
func (c AlertsConfig) Webhook() (*alerts.Webhook, error) {
	if strings.TrimSpace(c.WebhookURL) == "" {
		return nil, nil
	}
	minInterval, err := parseOptionalDuration("alerts.min_interval", c.MinInterval, time.Hour)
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
