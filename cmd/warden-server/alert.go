package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/cliui"
)

// runAlertTest sends one synthetic alert so operators can validate webhook
// credentials, network paths, and receiver formatting without waiting for a
// real renewal failure.
func runAlertTest(args []string) error {
	return runAlertTestUI(defaultUI(), args)
}

func runAlertTestUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "alert-test")
	url := fs.String("url", "", "webhook URL (required unless --dry-run)")
	timeout := fs.Duration("timeout", 10*time.Second, "per-attempt HTTP timeout")
	maxRetries := fs.Int("max-retries", 3, "additional delivery attempts after the first failure")
	retryDelay := fs.Duration("retry-delay", 2*time.Second, "base exponential backoff between attempts")
	dryRun := fs.Bool("dry-run", false, "print the JSON payload without sending it")

	scenarioName := fs.String("scenario", defaultAlertScenario, "scenario preset: renewal, expiry, ca-disconnect, disk-full, clock-skew, renewal-storm")
	listScenarios := fs.Bool("list-scenarios", false, "list scenario presets and exit")
	repeat := fs.Int("repeat", 1, "number of synthetic alerts to deliver (requires --url; max 10000)")
	concurrency := fs.Int("concurrency", 1, "number of concurrent senders used with --repeat")

	eventType := fs.String("type", alerts.EventRenewalFailed, "event type")
	severity := fs.String("severity", "error", "event severity (info, warning, error, or critical)")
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

	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("alert-test", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("alert-test", fs.Args())
	}
	if *listScenarios {
		writeAlertScenarioTable(os.Stdout)
		return nil
	}
	scenario, err := lookupAlertScenario(*scenarioName)
	if err != nil {
		return usageErr("alert-test: %v (run 'warden-server alert-test --list-scenarios')", err)
	}
	if *url == "" && !*dryRun {
		return usageErrHint(
			"pass --url URL, or use --dry-run to print the payload without sending",
			"alert-test: --url is required unless --dry-run is set",
		)
	}
	if *maxRetries < 0 {
		return usageErrHint("use 0 to disable retries", "alert-test: --max-retries must not be negative")
	}
	if *retryDelay <= 0 {
		return usageErrHint("use a positive duration such as 2s", "alert-test: --retry-delay must be positive")
	}
	if *timeout <= 0 {
		return usageErrHint("use a positive duration such as 10s", "alert-test: --timeout must be positive")
	}
	if *repeat < 1 || *repeat > maxAlertRepeat {
		return usageErr("alert-test: --repeat must be between 1 and %d", maxAlertRepeat)
	}
	if *concurrency < 1 {
		return usageErr("alert-test: --concurrency must be at least 1")
	}
	if *concurrency > *repeat {
		*concurrency = *repeat
	}
	if *dryRun && (*repeat != 1 || *concurrency != 1) {
		return usageErr("alert-test: --repeat/--concurrency require --url; dry-run prints one payload")
	}

	now := time.Now().UTC()
	event := scenario.event(now, strings.TrimSpace(*domain), strings.TrimSpace(*certID), strings.TrimSpace(*renewalID))

	// Explicit flags override the scenario preset; untouched fields keep the
	// scenario defaults so a single --scenario fully describes the drill.
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if visited["type"] {
		event.Type = strings.TrimSpace(*eventType)
	}
	if visited["severity"] {
		event.Severity = strings.TrimSpace(*severity)
	}
	if visited["title"] {
		event.Title = strings.TrimSpace(*title)
	}
	if visited["message"] {
		event.Message = strings.TrimSpace(*message)
	}
	if visited["cert-id"] {
		event.CertificateID = strings.TrimSpace(*certID)
	}
	if visited["domain"] {
		event.PrimaryDomain = strings.TrimSpace(*domain)
	}
	if visited["renewal-id"] {
		event.RenewalID = strings.TrimSpace(*renewalID)
	}
	if visited["trigger"] {
		event.Trigger = strings.TrimSpace(*trigger)
	}
	if visited["error"] {
		event.Error = strings.TrimSpace(*eventError)
	}
	if visited["days-left"] {
		if *daysLeft >= 0 {
			days := *daysLeft
			event.DaysLeft = &days
		} else {
			event.DaysLeft = nil
		}
	}
	if event.Title == "" {
		event.Title = "certwarden synthetic alert: " + event.PrimaryDomain
	}
	if event.Message == "" {
		event.Message = "synthetic webhook test for " + event.PrimaryDomain
	}
	if *dryRun {
		return writeJSON(ui.Out, event)
	}

	if !ui.Quiet() {
		ui.Stepf("alert-test: sending synthetic %s alert for %s", event.Type, event.PrimaryDomain)
	}
	webhook, err := alerts.NewWebhook(alerts.Config{
		URL:        *url,
		Timeout:    *timeout,
		MaxRetries: *maxRetries,
		RetryDelay: *retryDelay,
		Headers:    map[string]string(headers),
	})
	if err != nil {
		return withHint(err, "check the webhook URL and header syntax (--header 'Name: value')")
	}
	send := func(e alerts.Event) error {
		ctx, cancel := context.WithTimeout(context.Background(), *timeout*time.Duration(*maxRetries+2))
		defer cancel()
		return webhook.Send(ctx, e)
	}
	if *repeat == 1 {
		if err := send(event); err != nil {
			return withHint(fmt.Errorf("alert-test: %w", err), "check --url, --header, and the receiver status; use --dry-run to validate the payload")
		}
		ui.Printf("alert-test: webhook delivered\n")
		return nil
	}
	if err := deliverAlertBatch(send, event, *repeat, *concurrency); err != nil {
		return err
	}
	ui.Printf("alert-test: delivered %d alerts (scenario=%s, concurrency=%d)\n",
		*repeat, scenario.Name, *concurrency)
	return nil
}

// deliverAlertBatch sends total copies of event with unique certificate and
// renewal IDs. It is used to reproduce receiver behavior during a renewal or
// alert storm without touching production data.
func deliverAlertBatch(send func(alerts.Event) error, event alerts.Event, total, concurrency int) error {
	jobs := make(chan int)
	errsCh := make(chan error, total)
	var wg sync.WaitGroup
	for worker := 0; worker < concurrency; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				copy := event
				copy.CertificateID = fmt.Sprintf("%s-%03d", event.CertificateID, i+1)
				if event.RenewalID != "" {
					copy.RenewalID = fmt.Sprintf("%s-%03d", event.RenewalID, i+1)
				}
				if err := send(copy); err != nil {
					errsCh <- fmt.Errorf("alert %d: %w", i+1, err)
				}
			}
		}()
	}
	for i := 0; i < total; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	close(errsCh)
	var errs []error
	for err := range errsCh {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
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
