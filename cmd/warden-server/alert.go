package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

// runAlertTest sends one synthetic alert so operators can validate webhook
// credentials, network paths, and receiver formatting without waiting for a
// real renewal failure.
func runAlertTest(args []string) error {
	fs := flag.NewFlagSet("alert-test", flag.ContinueOnError)
	url := fs.String("url", "", "webhook URL (required unless --dry-run)")
	timeout := fs.Duration("timeout", 10*time.Second, "per-attempt HTTP timeout")
	maxRetries := fs.Int("max-retries", 3, "additional delivery attempts after the first failure")
	retryDelay := fs.Duration("retry-delay", 2*time.Second, "base exponential backoff between attempts")
	dryRun := fs.Bool("dry-run", false, "print the JSON payload without sending it")

	eventType := fs.String("type", alerts.EventRenewalFailed, "event type")
	severity := fs.String("severity", "error", "event severity (error or critical)")
	title := fs.String("title", "", "alert title")
	message := fs.String("message", "", "alert message")
	certID := fs.String("cert-id", "cert_alerttest", "certificate id placed in the payload")
	domain := fs.String("domain", "example.com", "primary domain placed in the payload")
	renewalID := fs.String("renewal-id", "ren_alerttest", "renewal id placed in the payload")
	trigger := fs.String("trigger", "manual", "renewal trigger placed in the payload")
	eventError := fs.String("error", "synthetic test alert", "error text placed in the payload")
	daysLeft := fs.Int("days-left", 5, "certificate days left; negative omits the field")

	headers := headersFlag{}
	fs.Var(headers, "header", "additional HTTP header in 'Name: value' form (repeatable)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *url == "" && !*dryRun {
		return errors.New("alert-test: --url is required unless --dry-run is set")
	}
	if *maxRetries < 0 {
		return errors.New("alert-test: --max-retries must not be negative")
	}
	if *retryDelay <= 0 {
		return errors.New("alert-test: --retry-delay must be positive")
	}

	now := time.Now().UTC()
	event := alerts.Event{
		Schema:        alerts.Schema,
		Type:          strings.TrimSpace(*eventType),
		Severity:      strings.TrimSpace(*severity),
		Title:         strings.TrimSpace(*title),
		Message:       strings.TrimSpace(*message),
		SentAt:        now,
		CertificateID: strings.TrimSpace(*certID),
		PrimaryDomain: strings.TrimSpace(*domain),
		RenewalID:     strings.TrimSpace(*renewalID),
		Trigger:       strings.TrimSpace(*trigger),
		Error:         strings.TrimSpace(*eventError),
	}
	if event.Title == "" {
		event.Title = "certwarden synthetic alert: " + event.PrimaryDomain
	}
	if event.Message == "" {
		event.Message = "synthetic webhook test for " + event.PrimaryDomain
	}
	if *daysLeft >= 0 {
		days := *daysLeft
		event.DaysLeft = &days
	}
	if *dryRun {
		return writeJSON(event)
	}

	webhook, err := alerts.NewWebhook(alerts.Config{
		URL:        *url,
		Timeout:    *timeout,
		MaxRetries: *maxRetries,
		RetryDelay: *retryDelay,
		Headers:    map[string]string(headers),
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout*time.Duration(*maxRetries+2))
	defer cancel()
	err = webhook.Send(ctx, event)
	closeCtx, closeCancel := context.WithTimeout(context.Background(), *timeout)
	defer closeCancel()
	if closeErr := webhook.Close(closeCtx); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("alert-test: %w", err)
	}
	fmt.Fprintln(os.Stdout, "alert-test: webhook delivered")
	return nil
}

// headersFlag collects repeated --header values into a request header map.
type headersFlag map[string]string

func (h headersFlag) String() string {
	if len(h) == 0 {
		return ""
	}
	parts := make([]string, 0, len(h))
	for key, value := range h {
		parts = append(parts, key+": "+value)
	}
	return strings.Join(parts, ", ")
}

func (h headersFlag) Set(value string) error {
	key, val, ok := strings.Cut(value, ":")
	if !ok {
		key, val, ok = strings.Cut(value, "=")
	}
	key = strings.TrimSpace(key)
	val = strings.TrimSpace(val)
	if !ok || key == "" {
		return fmt.Errorf("header %q must be 'Name: value'", value)
	}
	h[key] = val
	return nil
}
