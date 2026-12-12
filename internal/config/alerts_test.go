package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

func TestAlertRulesDefaultsToLadder(t *testing.T) {
	rules, err := (AlertsConfig{}).AlertRules()
	if err != nil {
		t.Fatalf("AlertRules: %v", err)
	}
	if len(rules) != len(alerts.DefaultRules()) {
		t.Fatalf("rules = %d, want %d", len(rules), len(alerts.DefaultRules()))
	}
}

func TestAlertsMinIntervalDuration(t *testing.T) {
	got, err := (AlertsConfig{}).MinIntervalDuration()
	if err != nil {
		t.Fatalf("default MinIntervalDuration: %v", err)
	}
	if got != time.Hour {
		t.Fatalf("default MinIntervalDuration = %s, want 1h", got)
	}

	got, err = (AlertsConfig{MinInterval: "0s"}).MinIntervalDuration()
	if err != nil {
		t.Fatalf("zero MinIntervalDuration: %v", err)
	}
	if got != 0 {
		t.Fatalf("zero MinIntervalDuration = %s, want 0", got)
	}

	if _, err := (AlertsConfig{MinInterval: "soon"}).MinIntervalDuration(); err == nil {
		t.Fatal("invalid min_interval accepted")
	}
}

func TestAlertRulesInlineAreValidatedAndCopied(t *testing.T) {
	inline := []alerts.Rule{{Name: "short", DaysBefore: 3, Severity: alerts.SeverityCritical}}
	rules, err := (AlertsConfig{Rules: inline}).AlertRules()
	if err != nil {
		t.Fatalf("AlertRules: %v", err)
	}
	rules[0].Name = "mutated"
	if inline[0].Name != "short" {
		t.Fatal("AlertRules did not copy the inline slice")
	}

	if _, err := (AlertsConfig{Rules: []alerts.Rule{{Name: "bad", DaysBefore: 3, Severity: "page"}}}).AlertRules(); err == nil {
		t.Fatal("AlertRules accepted an invalid severity")
	}
}

func TestAlertRulesLoadsFileAndRejectsMixedSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alert-rules.yaml")
	if err := alerts.SaveRulesFile(path, []alerts.Rule{{Name: "file-rule", DaysBefore: 5, Severity: alerts.SeverityWarning}}); err != nil {
		t.Fatalf("SaveRulesFile: %v", err)
	}
	rules, err := (AlertsConfig{RulesFile: path}).AlertRules()
	if err != nil {
		t.Fatalf("AlertRules: %v", err)
	}
	if len(rules) != 1 || rules[0].Name != "file-rule" {
		t.Fatalf("rules = %+v", rules)
	}

	if _, err := (AlertsConfig{
		RulesFile: path,
		Rules:     []alerts.Rule{{Name: "inline", DaysBefore: 5, Severity: alerts.SeverityInfo}},
	}).AlertRules(); err == nil {
		t.Fatal("AlertRules accepted rules_file and inline rules together")
	}
}

func TestAlertsValidateWithoutStartingWorkers(t *testing.T) {
	if err := (AlertsConfig{}).Validate(); err != nil {
		t.Fatalf("empty alerts config invalid: %v", err)
	}
	cases := map[string]AlertsConfig{
		"bad webhook":      {WebhookURL: "not-a-url"},
		"bad min interval": {MinInterval: "soon"},
		"negative retries": {MaxRetries: -1},
		"bad rule":         {Rules: []alerts.Rule{{Name: "bad", DaysBefore: -1, Severity: alerts.SeverityInfo}}},
		"smtp host only":   {SMTP: SMTPConfig{Host: "smtp.example.com"}},
		"smtp no host":     {SMTP: SMTPConfig{Enabled: true}},
		"smtp no from":     {SMTP: SMTPConfig{Enabled: true, Host: "smtp.example.com", To: []string{"a@example.com"}}},
		"smtp no to":       {SMTP: SMTPConfig{Enabled: true, Host: "smtp.example.com", From: "a@example.com"}},
		"smtp bad tls":     {SMTP: SMTPConfig{Enabled: true, Host: "smtp.example.com", From: "a@example.com", To: []string{"b@example.com"}, TLS: "ssl"}},
		"smtp two secrets": {SMTP: SMTPConfig{Enabled: true, Host: "smtp.example.com", From: "a@example.com", To: []string{"b@example.com"}, PasswordFile: "/x", PasswordEnv: "Y"}},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			if err := cfg.Validate(); err == nil {
				t.Fatalf("Validate accepted %+v", cfg)
			}
		})
	}
}

func TestSMTPChannelDisabledAndEnabled(t *testing.T) {
	channel, err := (SMTPConfig{}).Channel()
	if err != nil || channel != nil {
		t.Fatalf("disabled Channel = %v, %v", channel, err)
	}
	channel, err = (SMTPConfig{
		Enabled: true,
		Host:    "smtp.example.com",
		From:    "certwarden@example.com",
		To:      []string{"oncall@example.com"},
		TLS:     alerts.SMTPTLSStartTLS,
		Timeout: "5s",
	}).Channel()
	if err != nil {
		t.Fatalf("Channel: %v", err)
	}
	if channel == nil {
		t.Fatal("Channel returned nil for an enabled config")
	}
	if err := channel.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestSMTPChannelReadsPasswordFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smtp-password")
	if err := os.WriteFile(path, []byte("s3cret\r\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	channel, err := (SMTPConfig{
		Enabled:      true,
		Host:         "smtp.example.com",
		From:         "certwarden@example.com",
		To:           []string{"oncall@example.com"},
		PasswordFile: path,
	}).Channel()
	if err != nil {
		t.Fatalf("Channel: %v", err)
	}
	_ = channel.Close(context.Background())

	if _, err := (SMTPConfig{
		Enabled:      true,
		Host:         "smtp.example.com",
		From:         "certwarden@example.com",
		To:           []string{"oncall@example.com"},
		PasswordFile: filepath.Join(t.TempDir(), "missing"),
	}).Channel(); err == nil {
		t.Fatal("Channel accepted a missing password file")
	}
}

func TestNotifierCombinesConfiguredChannels(t *testing.T) {
	channel, err := (AlertsConfig{}).Notifier()
	if err != nil || channel != nil {
		t.Fatalf("empty Notifier = %v, %v", channel, err)
	}
	webhookOnly, err := (AlertsConfig{WebhookURL: "https://example.com/hook"}).Notifier()
	if err != nil {
		t.Fatalf("webhook Notifier: %v", err)
	}
	if _, ok := webhookOnly.(*alerts.Webhook); !ok {
		t.Fatalf("webhook Notifier type = %T", webhookOnly)
	}
	_ = webhookOnly.Close(context.Background())

	both, err := (AlertsConfig{
		WebhookURL: "https://example.com/hook",
		SMTP: SMTPConfig{
			Enabled: true,
			Host:    "smtp.example.com",
			From:    "certwarden@example.com",
			To:      []string{"oncall@example.com"},
		},
	}).Notifier()
	if err != nil {
		t.Fatalf("combined Notifier: %v", err)
	}
	fanout, ok := both.(*alerts.Fanout)
	if !ok {
		t.Fatalf("combined Notifier type = %T", both)
	}
	if fanout.Len() != 2 {
		t.Fatalf("fanout channels = %d, want 2", fanout.Len())
	}
	_ = both.Close(context.Background())
}

func TestServerRedactHidesSMTPSecretLocations(t *testing.T) {
	cfg := ServerConfig{Alerts: AlertsConfig{
		WebhookURL: "https://hooks.example.com/secret",
		SMTP: SMTPConfig{
			PasswordFile: "/run/secrets/smtp",
			PasswordEnv:  "SMTP_PASSWORD",
		},
	}}
	out := cfg.Redact()
	if out.Alerts.WebhookURL != "***" || out.Alerts.SMTP.PasswordFile != "***" || out.Alerts.SMTP.PasswordEnv != "***" {
		t.Fatalf("redacted alerts = %+v", out.Alerts)
	}
}

func TestServerValidateChecksAlertRulesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	cfg := ServerConfig{
		DataDir: "/var/lib/certwarden",
		Alerts:  AlertsConfig{RulesFile: path},
	}
	cfg.applyDefaults()
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "rules_file") {
		t.Fatalf("Validate error = %v, want rules_file failure", err)
	}
}
