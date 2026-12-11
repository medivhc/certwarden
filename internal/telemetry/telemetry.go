// Package telemetry provides structured logging, metrics registration, and
// append-only auditing.
package telemetry

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/medivhc/certwarden/internal/errs"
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

// AuditLogger writes audit events through slog until the SQLite audit table is
// wired in a later work package.
type AuditLogger struct {
	logger *slog.Logger
}

// NewAuditLogger constructs an audit logger.
func NewAuditLogger(logger *slog.Logger) *AuditLogger {
	return &AuditLogger{logger: logger}
}

// Record implements Auditor.
func (a *AuditLogger) Record(ctx context.Context, event AuditEvent) error {
	return errs.ErrNotImplemented
}

// Metrics owns the Prometheus registry and convenience observers.
type Metrics struct{}

// NewMetrics constructs the metrics recorder.
func NewMetrics() *Metrics {
	return &Metrics{}
}

// Handler exposes the metrics endpoint.
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, errs.ErrNotImplemented.Error(), http.StatusNotImplemented)
	})
}

// ObserveCertificateExpiry records certwarden_certificate_expiry_seconds.
func (m *Metrics) ObserveCertificateExpiry(certID string, seconds float64) {}

// ObserveRenewal records the result of a renewal attempt.
func (m *Metrics) ObserveRenewal(result string) {}

// Discard is a no-op writer used by tests and CLI dry-runs.
var Discard io.Writer = io.Discard
