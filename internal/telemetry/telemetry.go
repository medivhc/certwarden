// Package telemetry provides structured logging, Prometheus-compatible
// metrics, and append-only auditing.
package telemetry

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NewLogger builds a slog logger. format is "json" or "text".
func NewLogger(level, format string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: lvl}
	var handler slog.Handler
	if format == "text" {
		handler = slog.NewTextHandler(os.Stderr, opts)
	} else {
		handler = slog.NewJSONHandler(os.Stderr, opts)
	}
	return slog.New(handler)
}

// AuditEvent is one administrative or security-relevant action.
type AuditEvent struct {
	At         time.Time
	Actor      string
	Action     string
	Target     string
	DetailJSON string
	RequestID  string
}

// Auditor records audit events durably.
type Auditor interface {
	Record(ctx context.Context, event AuditEvent) error
}

// AuditLogger writes audit events through slog. A SQLite-backed auditor can be
// wired in later without changing callers.
type AuditLogger struct {
	logger *slog.Logger
}

// NewAuditLogger constructs an audit logger.
func NewAuditLogger(logger *slog.Logger) *AuditLogger {
	return &AuditLogger{logger: logger}
}

// Record implements Auditor. Audit events are emitted at info level so they
// remain visible even when debug logging is disabled.
func (a *AuditLogger) Record(ctx context.Context, event AuditEvent) error {
	if a == nil {
		return nil
	}
	logger := a.logger
	if logger == nil {
		logger = slog.Default()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	at := event.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "audit",
		slog.Time("at", at.UTC()),
		slog.String("actor", event.Actor),
		slog.String("action", event.Action),
		slog.String("target", event.Target),
		slog.String("request_id", event.RequestID),
		slog.String("detail_json", clip(event.DetailJSON, 2048)),
	)
	return nil
}

type metricType string

const (
	metricCounter metricType = "counter"
	metricGauge   metricType = "gauge"
)

type metricFamily struct {
	name   string
	help   string
	kind   metricType
	values map[string]float64
}

// Metrics is a small, dependency-free Prometheus text exposition registry.
// Keeping the registry small makes the server binary lean; a future migration
// to client_golang can preserve the public Observe* methods.
type Metrics struct {
	mu       sync.RWMutex
	families map[string]*metricFamily
}

// NewMetrics constructs an empty metrics registry.
func NewMetrics() *Metrics {
	return &Metrics{families: make(map[string]*metricFamily)}
}

func (m *Metrics) family(name, help string, kind metricType) *metricFamily {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.families == nil {
		m.families = make(map[string]*metricFamily)
	}
	fam, ok := m.families[name]
	if !ok {
		fam = &metricFamily{name: name, help: help, kind: kind, values: make(map[string]float64)}
		m.families[name] = fam
	}
	return fam
}

func (m *Metrics) add(name, help string, kind metricType, labels map[string]string, delta float64) {
	fam := m.family(name, help, kind)
	if fam == nil {
		return
	}
	m.mu.Lock()
	fam.values[labelKey(labels)] += delta
	m.mu.Unlock()
}

func (m *Metrics) set(name, help string, kind metricType, labels map[string]string, value float64) {
	fam := m.family(name, help, kind)
	if fam == nil {
		return
	}
	m.mu.Lock()
	fam.values[labelKey(labels)] = value
	m.mu.Unlock()
}

// replace swaps the whole value set of a family. It is used for projections
// whose label sets shrink when certificates disappear.
func (m *Metrics) replace(name, help string, kind metricType, values map[string]float64) {
	fam := m.family(name, help, kind)
	if fam == nil {
		return
	}
	m.mu.Lock()
	fam.values = values
	m.mu.Unlock()
}

// ObserveCertificateExpiry records certwarden_certificate_expiry_seconds.
// domain is the certificate's primary domain.
func (m *Metrics) ObserveCertificateExpiry(domain string, seconds float64) {
	m.set("certwarden_certificate_expiry_seconds",
		"Seconds until the currently issued certificate expires.",
		metricGauge, map[string]string{"domain": domain}, seconds)
}

// ObserveRenewal records the result of a renewal attempt.
func (m *Metrics) ObserveRenewal(result string) {
	m.add("certwarden_renewals_total", "Certificate renewal attempts by result.",
		metricCounter, map[string]string{"result": result}, 1)
}

// ObserveRenewalDuration records how long the last renewal attempt took. The
// label carries succeeded/failed/timeout so a slow CA round trip is visible
// separately from a hard failure.
func (m *Metrics) ObserveRenewalDuration(result string, d time.Duration) {
	m.set("certwarden_renewal_duration_seconds", "Duration of the last renewal attempt in seconds.",
		metricGauge, map[string]string{"result": result}, d.Seconds())
}

// SetAlertTotal records durable alert records in one lifecycle status.
func (m *Metrics) SetAlertTotal(status string, total int) {
	m.set("certwarden_alerts_total", "Durable alert records by lifecycle status.",
		metricGauge, map[string]string{"status": status}, float64(total))
}

// SetAlertSilences records the number of currently active silences.
func (m *Metrics) SetAlertSilences(total int) {
	m.set("certwarden_alert_silences_total", "Active alert silences.",
		metricGauge, nil, float64(total))
}

// ObserveSchedulerTick records how long the renewal scheduler's scan phase
// took. It is a gauge because the alert only cares about the latest scan; the
// p20 capacity guidance uses a 30s threshold (10% of the default 5m cadence).
func (m *Metrics) ObserveSchedulerTick(d time.Duration) {
	m.set("certwarden_scheduler_tick_seconds", "Duration of the last renewal scheduler scan in seconds.",
		metricGauge, nil, d.Seconds())
}

// ObserveOrder records an order state transition.
func (m *Metrics) ObserveOrder(status, challenge string) {
	m.add("certwarden_orders_total", "ACME orders by status and challenge type.",
		metricCounter, map[string]string{"status": status, "challenge": challenge}, 1)
}

// ObserveACMEAttempt records one issuance attempt against a CA. result is
// success, retryable_error, permanent_error, or circuit_open.
func (m *Metrics) ObserveACMEAttempt(ca, result string) {
	m.add("certwarden_acme_attempts_total", "ACME issuance attempts by CA and result.",
		metricCounter, map[string]string{"ca": ca, "result": result}, 1)
}

// ObserveACMFallback records an ordered transition from one CA to another.
func (m *Metrics) ObserveACMFallback(from, to string) {
	m.add("certwarden_acme_fallbacks_total", "ACME fallback transitions between CAs.",
		metricCounter, map[string]string{"from": from, "to": to}, 1)
}

// ObserveDistributionRequest records an agent API response code.
func (m *Metrics) ObserveDistributionRequest(code string) {
	m.add("certwarden_distribution_requests_total", "Agent distribution API requests by response code.",
		metricCounter, map[string]string{"code": code}, 1)
}

// ObserveDNS records a DNS-01 present/cleanup outcome and its duration.
func (m *Metrics) ObserveDNS(provider, result string, duration time.Duration) {
	labels := map[string]string{"provider": provider, "result": result}
	m.add("certwarden_dns_present_total", "DNS-01 present operations by provider and result.",
		metricCounter, labels, 1)
	m.set("certwarden_dns_present_seconds", "Last DNS-01 present operation duration in seconds.",
		metricGauge, labels, duration.Seconds())
}

// ObserveDashboardPublish records a dashboard publication attempt.
func (m *Metrics) ObserveDashboardPublish(result string) {
	m.add("certwarden_dashboard_publish_total", "Dashboard publication attempts by result.",
		metricCounter, map[string]string{"result": result}, 1)
}

// SetCertificateTotal records the number of certificates in one lifecycle
// state.
func (m *Metrics) SetCertificateTotal(status string, total int) {
	m.set("certwarden_certificates_total", "Logical certificates by lifecycle status.",
		metricGauge, map[string]string{"status": status}, float64(total))
}

// SetAgentTotal records the number of registered agents in one lifecycle
// status. serve refreshes it from SQLite on the dashboard cadence so
// /metrics and the dashboard agree on the fleet size.
func (m *Metrics) SetAgentTotal(status string, total int) {
	m.set("certwarden_agents_total", "Registered agents by lifecycle status.",
		metricGauge, map[string]string{"status": status}, float64(total))
}

// SetAgentLastSeen records an agent's last successful report time.
func (m *Metrics) SetAgentLastSeen(agent string, at time.Time) {
	seconds := float64(0)
	if !at.IsZero() {
		seconds = float64(at.Unix())
	}
	m.set("certwarden_agent_last_seen_seconds", "Unix timestamp of the last agent report.",
		metricGauge, map[string]string{"agent": agent}, seconds)
}

// SetAgentLastSeenSeries replaces certwarden_agent_last_seen_seconds with the
// current per-agent projection. Replacing the family (rather than setting one
// label at a time) removes series for agents that were deleted or revoked, so
// /metrics never keeps paging on an intentionally retired node.
func (m *Metrics) SetAgentLastSeenSeries(byAgent map[string]time.Time) {
	values := make(map[string]float64, len(byAgent))
	for agent, at := range byAgent {
		if at.IsZero() {
			continue
		}
		values[labelKey(map[string]string{"agent": agent})] = float64(at.Unix())
	}
	m.replace("certwarden_agent_last_seen_seconds",
		"Unix timestamp of the last agent report.",
		metricGauge, values)
}

// SetCertificateExpiries replaces certwarden_certificate_expiry_seconds with
// the current per-domain projection. Replacing the family (rather than setting
// individual domains) removes series for certificates that were deleted, so
// /metrics never keeps alerting on a stale domain.
func (m *Metrics) SetCertificateExpiries(byDomain map[string]float64) {
	values := make(map[string]float64, len(byDomain))
	for domain, seconds := range byDomain {
		values[labelKey(map[string]string{"domain": domain})] = seconds
	}
	m.replace("certwarden_certificate_expiry_seconds",
		"Seconds until the currently issued certificate expires.",
		metricGauge, values)
}

// SetDashboardCertificateState records one derived dashboard state count
// (ok/warning/critical/expired/revoked). It mirrors the dashboard summary so
// operators can compare the page with /metrics directly.
func (m *Metrics) SetDashboardCertificateState(state string, total int) {
	m.set("certwarden_dashboard_certificates_total",
		"Certificates by derived dashboard state.",
		metricGauge, map[string]string{"state": state}, float64(total))
}

// SetDashboardDrift records the number of certificates with at least one
// drifting agent, matching the dashboard summary's drift counter.
func (m *Metrics) SetDashboardDrift(total int) {
	m.set("certwarden_dashboard_drift_total",
		"Certificates with at least one agent reporting a different version or fingerprint.",
		metricGauge, nil, float64(total))
}

// ObserveHealth records a readiness aggregate result.
func (m *Metrics) ObserveHealth(status string) {
	m.add("certwarden_health_checks_total", "Readiness checks by aggregate status.",
		metricCounter, map[string]string{"status": status}, 1)
}

// ObserveHTTP records one completed HTTP request.
func (m *Metrics) ObserveHTTP(method string, status int, duration time.Duration) {
	code := strconv.Itoa(status)
	labels := map[string]string{"method": method, "code": code}
	m.add("certwarden_http_requests_total", "HTTP requests by method and status code.",
		metricCounter, labels, 1)
	m.set("certwarden_http_request_duration_seconds", "Last HTTP request duration in seconds.",
		metricGauge, labels, duration.Seconds())
}

// Middleware records request counts and durations. It is safe on a nil
// registry.
func (m *Metrics) Middleware(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		m.ObserveHTTP(r.Method, rec.status, time.Since(start))
	})
}

// DistributionMiddleware records the response code of agent distribution API
// requests. It complements Middleware, which aggregates all HTTP traffic; the
// narrower family backs CertwardenDistributionErrors. It is safe on a nil
// registry.
func (m *Metrics) DistributionMiddleware(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		m.ObserveDistributionRequest(strconv.Itoa(rec.status))
	})
}

// Handler exposes the metrics endpoint in Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodHead {
			return
		}
		_, _ = io.WriteString(w, m.Render())
	})
}

// Render returns the current metrics exposition. It is deterministic (families
// and label sets are sorted) so tests can assert on the output.
func (m *Metrics) Render() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	names := make([]string, 0, len(m.families))
	for name := range m.families {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		fam := m.families[name]
		if fam == nil {
			continue
		}
		labelSets := make([]string, 0, len(fam.values))
		for labels := range fam.values {
			labelSets = append(labelSets, labels)
		}
		sort.Strings(labelSets)
		help := strings.ReplaceAll(fam.help, "\n", " ")
		fmt.Fprintf(&b, "# HELP %s %s\n", fam.name, help)
		fmt.Fprintf(&b, "# TYPE %s %s\n", fam.name, fam.kind)
		for _, labels := range labelSets {
			value := fam.values[labels]
			if labels == "" {
				fmt.Fprintf(&b, "%s %s\n", fam.name, formatFloat(value))
			} else {
				fmt.Fprintf(&b, "%s{%s} %s\n", fam.name, labels, formatFloat(value))
			}
		}
	}
	m.mu.RUnlock()
	return b.String()
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.wrote {
		return
	}
	r.status = code
	r.wrote = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(body []byte) (int, error) {
	if !r.wrote {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(body)
}

func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func labelKey(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf(`%s="%s"`, key, escapeLabel(labels[key])))
	}
	return strings.Join(parts, ",")
}

func escapeLabel(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return value
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}

func clip(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	return value[:limit]
}

// Discard is a no-op writer used by tests and CLI dry-runs.
var Discard io.Writer = io.Discard
