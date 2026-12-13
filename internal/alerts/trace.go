package alerts

import (
	"context"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/tracing"
)

// Trace event names form the stable bridge between the alert rule engine and
// tracekit consumers (NDJSON tailers, dashboards, incident tooling). Keep the
// names stable: they are part of the documented monitoring contract.
const (
	// TraceEventExpiry is emitted when an expiry rule transitions a
	// certificate into a more urgent tier.
	TraceEventExpiry = "alert.certificate.expiring"
	// TraceEventRenewalFailed is emitted when a scheduled renewal is marked
	// failed, regardless of whether a webhook/SMTP channel is configured.
	TraceEventRenewalFailed = "alert.renewal.failed"
	// TraceEventExpiryRecovered is emitted when an expiry alert resolves.
	TraceEventExpiryRecovered = "alert.certificate.recovered"
	// TraceEventRenewalRecovered is emitted when a renewal failure resolves.
	TraceEventRenewalRecovered = "alert.renewal.recovered"
)

// TraceEventName maps an alert payload type to its tracekit event name.
// Unknown types are prefixed with "alert." so custom notifiers added later
// still produce queryable events.
func TraceEventName(eventType string) string {
	switch eventType {
	case EventExpiryWarning:
		return TraceEventExpiry
	case EventRenewalFailed:
		return TraceEventRenewalFailed
	case EventExpiryRecovered:
		return TraceEventExpiryRecovered
	case EventRenewalRecovered:
		return TraceEventRenewalRecovered
	default:
		name := strings.TrimSpace(eventType)
		if name == "" {
			return "alert.event"
		}
		return "alert." + name
	}
}

// Trace records one alert as a structured tracekit event.
//
// It is deliberately independent from delivery: rules produce trace events even
// when no webhook or SMTP channel is configured, so the monitoring contract is
// observable on every deployment. The event carries only the same certificate
// metadata and clipped error text as the webhook payload; private keys, tokens,
// and DNS credentials are never included.
func Trace(ctx context.Context, event Event) {
	if ctx == nil {
		ctx = context.Background()
	}
	level := tracing.LevelInfo
	switch event.Severity {
	case SeverityCritical, "error":
		level = tracing.LevelError
	case SeverityWarning:
		level = tracing.LevelWarn
	}

	// tracekit reserves a fixed 256-byte KV budget per event and drops the
	// remainder once it is full. Emit the fields needed to correlate an alert
	// first (certificate, tier, expiry), and keep free-form text such as the
	// error last so it can never crowd out the identifiers.
	fields := make([]tracing.Field, 0, 10)
	addString := func(key, value string) {
		if strings.TrimSpace(value) != "" {
			fields = append(fields, tracing.Str(key, value))
		}
	}
	addString("certificate_id", event.CertificateID)
	addString("severity", event.Severity)
	addString("alert_type", event.Type)
	addString("rule", event.Rule)
	if event.DaysLeft != nil {
		fields = append(fields, tracing.Int("days_left", int64(*event.DaysLeft)))
	}
	if event.NotAfter != nil && !event.NotAfter.IsZero() {
		fields = append(fields, tracing.Str("not_after", event.NotAfter.UTC().Format(time.RFC3339)))
	}
	addString("primary_domain", event.PrimaryDomain)
	addString("renewal_id", event.RenewalID)
	addString("trigger", event.Trigger)
	addString("error", event.Error)
	tracing.Emit(ctx, level, TraceEventName(event.Type), fields...)
}
