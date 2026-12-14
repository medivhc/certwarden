package telemetry

import "sort"

// MetricDoc is the operator-facing contract for one Prometheus metric family.
// The documentation and alert-rule tests read this catalog, so a new metric is
// not complete until it is described here and in docs/TELEMETRY.md.
type MetricDoc struct {
	// Name is the fully qualified Prometheus metric name.
	Name string
	// Type is "counter" or "gauge".
	Type string
	// Help is the stable HELP text exposed on /metrics.
	Help string
	// Labels lists every label key in sorted order.
	Labels []string
	// Producer identifies the component that writes the family.
	Producer string
	// Cadence describes when the family changes.
	Cadence string
	// Wired reports whether the production serve path currently emits the
	// family. Reserved families are still safe to document and load in rules,
	// but have no samples until their subsystem is connected.
	Wired bool
}

var metricCatalog = []MetricDoc{
	{
		Name: "certwarden_acme_attempts_total", Type: "counter",
		Help:     "ACME issuance attempts by CA and result.",
		Labels:   []string{"ca", "result"},
		Producer: "ACME issuer", Cadence: "per issuance attempt", Wired: true,
	},
	{
		Name: "certwarden_acme_fallbacks_total", Type: "counter",
		Help:     "ACME fallback transitions between CAs.",
		Labels:   []string{"from", "to"},
		Producer: "ACME issuer", Cadence: "per CA fallback", Wired: true,
	},
	{
		Name: "certwarden_agent_last_seen_seconds", Type: "gauge",
		Help:     "Unix timestamp of the last agent report.",
		Labels:   []string{"agent"},
		Producer: "serve inventory", Cadence: "dashboard.refresh_interval", Wired: true,
	},
	{
		Name: "certwarden_agents_total", Type: "gauge",
		Help:     "Registered agents by lifecycle status.",
		Labels:   []string{"status"},
		Producer: "serve inventory", Cadence: "dashboard.refresh_interval", Wired: true,
	},
	{
		Name: "certwarden_alert_silences_total", Type: "gauge",
		Help:     "Active alert silences.",
		Producer: "serve inventory", Cadence: "dashboard.refresh_interval", Wired: true,
	},
	{
		Name: "certwarden_alerts_total", Type: "gauge",
		Help:     "Durable alert records by lifecycle status.",
		Labels:   []string{"status"},
		Producer: "serve inventory", Cadence: "dashboard.refresh_interval", Wired: true,
	},
	{
		Name: "certwarden_certificate_expiry_seconds", Type: "gauge",
		Help:     "Seconds until the currently issued certificate expires.",
		Labels:   []string{"domain"},
		Producer: "serve inventory", Cadence: "dashboard.refresh_interval", Wired: true,
	},
	{
		Name: "certwarden_certificates_total", Type: "gauge",
		Help:     "Logical certificates by lifecycle status.",
		Labels:   []string{"status"},
		Producer: "serve inventory", Cadence: "dashboard.refresh_interval", Wired: true,
	},
	{
		Name: "certwarden_dashboard_certificates_total", Type: "gauge",
		Help:     "Certificates by derived dashboard state.",
		Labels:   []string{"state"},
		Producer: "serve inventory", Cadence: "dashboard.refresh_interval", Wired: true,
	},
	{
		Name: "certwarden_dashboard_drift_total", Type: "gauge",
		Help:     "Certificates with at least one agent reporting a different version or fingerprint.",
		Producer: "serve inventory", Cadence: "dashboard.refresh_interval", Wired: true,
	},
	{
		Name: "certwarden_dashboard_publish_total", Type: "counter",
		Help:     "Dashboard publication attempts by result.",
		Labels:   []string{"result"},
		Producer: "dashboard publisher", Cadence: "per publication", Wired: true,
	},
	{
		Name: "certwarden_distribution_requests_total", Type: "counter",
		Help:     "Agent distribution API requests by response code.",
		Labels:   []string{"code"},
		Producer: "distribution API", Cadence: "per request", Wired: false,
	},
	{
		Name: "certwarden_dns_present_seconds", Type: "gauge",
		Help:     "Last DNS-01 present operation duration in seconds.",
		Labels:   []string{"provider", "result"},
		Producer: "DNS-01 solver", Cadence: "per challenge", Wired: false,
	},
	{
		Name: "certwarden_dns_present_total", Type: "counter",
		Help:     "DNS-01 present operations by provider and result.",
		Labels:   []string{"provider", "result"},
		Producer: "DNS-01 solver", Cadence: "per challenge", Wired: false,
	},
	{
		Name: "certwarden_health_checks_total", Type: "counter",
		Help:     "Readiness checks by aggregate status.",
		Labels:   []string{"status"},
		Producer: "readiness endpoint", Cadence: "per readiness probe", Wired: true,
	},
	{
		Name: "certwarden_http_request_duration_seconds", Type: "gauge",
		Help:     "Last HTTP request duration in seconds.",
		Labels:   []string{"code", "method"},
		Producer: "HTTP middleware", Cadence: "per request", Wired: true,
	},
	{
		Name: "certwarden_http_requests_total", Type: "counter",
		Help:     "HTTP requests by method and status code.",
		Labels:   []string{"code", "method"},
		Producer: "HTTP middleware", Cadence: "per request", Wired: true,
	},
	{
		Name: "certwarden_orders_total", Type: "counter",
		Help:     "ACME orders by status and challenge type.",
		Labels:   []string{"challenge", "status"},
		Producer: "ACME order worker", Cadence: "per order transition", Wired: true,
	},
	{
		Name: "certwarden_renewal_duration_seconds", Type: "gauge",
		Help:     "Duration of the last renewal attempt in seconds.",
		Labels:   []string{"result"},
		Producer: "renewal scheduler", Cadence: "per renewal attempt", Wired: true,
	},
	{
		Name: "certwarden_renewals_total", Type: "counter",
		Help:     "Certificate renewal attempts by result.",
		Labels:   []string{"result"},
		Producer: "renewal scheduler", Cadence: "per renewal attempt", Wired: true,
	},
	{
		Name: "certwarden_scheduler_tick_seconds", Type: "gauge",
		Help:     "Duration of the last renewal scheduler scan in seconds.",
		Producer: "renewal scheduler", Cadence: "per scheduler scan", Wired: true,
	},
}

// Catalog returns a sorted copy of the metric documentation. Callers may
// mutate the returned slice and label lists without affecting the registry.
func Catalog() []MetricDoc {
	out := make([]MetricDoc, len(metricCatalog))
	for i, doc := range metricCatalog {
		out[i] = doc
		out[i].Labels = append([]string(nil), doc.Labels...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
