// Package tracing wires the fleet-wide tracekit tracer into certwarden.
//
// Events are emitted through tracekit's non-blocking ring and persisted as
// NDJSON segments. The default directory is ./out and can be overridden with
// CERTWARDEN_TRACE_DIR (or Config.Dir when embedding the package).
package tracing

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"medivhc/tracekit"
)

// DefaultPath is the documented NDJSON location. tracekit writes immutable
// segment files (tracekit-<start>-<seq>.ndjson) into the parent directory.
const DefaultPath = "./out/trace.ndjson"

// defaultDir keeps the documented ./out path (not the cleaned "out").
const defaultDir = "./out"

// Level is tracekit's severity level.
type Level = tracekit.Level

// Field is one structured key/value pair. Re-exporting the constructors keeps
// callers free of a direct tracekit dependency.
type Field = tracekit.Field

// Span is a tracekit span value.
type Span = tracekit.Span

const (
	LevelTrace Level = tracekit.LevelTrace
	LevelDebug Level = tracekit.LevelDebug
	LevelInfo  Level = tracekit.LevelInfo
	LevelWarn  Level = tracekit.LevelWarn
	LevelError Level = tracekit.LevelError
	LevelFatal Level = tracekit.LevelFatal
)

// Str builds a string field.
func Str(key, value string) Field { return tracekit.Str(key, value) }

// Int builds a signed integer field.
func Int(key string, value int64) Field { return tracekit.Int(key, value) }

// Uint builds an unsigned integer field.
func Uint(key string, value uint64) Field { return tracekit.Uint(key, value) }

// Bool builds a boolean field.
func Bool(key string, value bool) Field { return tracekit.Bool(key, value) }

// Float builds a float field.
func Float(key string, value float64) Field { return tracekit.Float(key, value) }

// Dur builds a duration field (encoded as nanoseconds).
func Dur(key string, value time.Duration) Field { return tracekit.Dur(key, value) }

// Config controls the process tracer.
type Config struct {
	// Dir is the NDJSON segment directory. Empty uses DefaultDir.
	Dir string
	// Capacity is the ring capacity in events. Zero uses tracekit's default.
	Capacity int
	// SegmentBytes is the approximate segment rotation threshold.
	SegmentBytes int64
	// FlushInterval is the background drain period.
	FlushInterval time.Duration
	// MinLevel filters events below this level.
	MinLevel Level
}

// Runtime owns the initialized default tracer.
type Runtime struct {
	tracer *tracekit.Tracer
	dir    string
}

// Init creates the process tracer and makes it tracekit's default. Callers
// must Close the returned Runtime on shutdown.
func Init(cfg Config) (*Runtime, error) {
	if strings.TrimSpace(cfg.Dir) == "" {
		cfg.Dir = DefaultDir()
	}
	tr, err := tracekit.Init(tracekit.Config{
		Capacity:      cfg.Capacity,
		Dir:           cfg.Dir,
		SegmentBytes:  cfg.SegmentBytes,
		FlushInterval: cfg.FlushInterval,
		MinLevel:      cfg.MinLevel,
	})
	if err != nil {
		return nil, fmt.Errorf("tracing: initialize tracekit: %w", err)
	}
	return &Runtime{tracer: tr, dir: cfg.Dir}, nil
}

// InitFromEnv initializes tracing from the certwarden environment.
//
//	CERTWARDEN_TRACE=off       disable tracing entirely
//	CERTWARDEN_TRACE_PATH      NDJSON path, e.g. ./out/trace.ndjson
//	CERTWARDEN_TRACE_DIR       NDJSON segment directory (overrides PATH)
//	CERTWARDEN_TRACE_LEVEL     trace|debug|info|warn|error|fatal (default info)
//	CERTWARDEN_TRACE_CAPACITY  ring capacity in events
func InitFromEnv() (*Runtime, error) {
	if traceDisabled(os.Getenv("CERTWARDEN_TRACE")) {
		return &Runtime{}, nil
	}
	cfg := Config{Dir: DefaultDir(), MinLevel: LevelInfo}
	if raw := strings.TrimSpace(os.Getenv("CERTWARDEN_TRACE_LEVEL")); raw != "" {
		level, ok := tracekit.ParseLevel(strings.ToLower(raw))
		if !ok {
			return nil, fmt.Errorf("tracing: invalid CERTWARDEN_TRACE_LEVEL %q", raw)
		}
		cfg.MinLevel = level
	}
	if raw := strings.TrimSpace(os.Getenv("CERTWARDEN_TRACE_CAPACITY")); raw != "" {
		capacity, err := strconv.Atoi(raw)
		if err != nil || capacity < 0 {
			return nil, fmt.Errorf("tracing: invalid CERTWARDEN_TRACE_CAPACITY %q", raw)
		}
		cfg.Capacity = capacity
	}
	return Init(cfg)
}

// DefaultDir returns the configured segment directory. CERTWARDEN_TRACE_DIR
// wins; otherwise CERTWARDEN_TRACE_PATH's parent is used; otherwise ./out.
func DefaultDir() string {
	if dir := strings.TrimSpace(os.Getenv("CERTWARDEN_TRACE_DIR")); dir != "" {
		return dir
	}
	if path := strings.TrimSpace(os.Getenv("CERTWARDEN_TRACE_PATH")); path != "" {
		return resolveDir(path)
	}
	return defaultDir
}

// resolveDir maps an NDJSON path to tracekit's segment directory.
func resolveDir(path string) string {
	if path == "-" {
		return ""
	}
	if filepath.Ext(path) == "" {
		return path
	}
	return filepath.Dir(path)
}

// Close flushes and closes the tracer. It is safe on a disabled Runtime.
func (r *Runtime) Close() error {
	if r == nil || r.tracer == nil {
		return nil
	}
	return r.tracer.Close()
}

// Flush drains the ring and flushes the current NDJSON segment.
func (r *Runtime) Flush() error {
	if r == nil || r.tracer == nil {
		return nil
	}
	return r.tracer.Flush()
}

// Dir returns the configured NDJSON segment directory.
func (r *Runtime) Dir() string {
	if r == nil {
		return ""
	}
	return r.dir
}

// Emit records one event on this runtime's tracer.
func (r *Runtime) Emit(level Level, event string, fields ...Field) {
	if r == nil || r.tracer == nil {
		return
	}
	r.tracer.Emit(level, event, fields...)
}

// Start begins a span and returns a context carrying it.
func Start(ctx context.Context, name string) (context.Context, Span) {
	return tracekit.StartSpanContext(ctx, name)
}

// End finishes the span carried by ctx.
func End(ctx context.Context) {
	tracekit.EndSpanContext(ctx)
}

// Emit records an event attached to the span carried by ctx. When ctx has no
// span the event is still recorded, just without a trace id.
func Emit(ctx context.Context, level Level, event string, fields ...Field) {
	if span, ok := tracekit.SpanFromContext(ctx); ok {
		tracekit.EmitSpan(span, level, event, fields...)
		return
	}
	tracekit.Emit(level, event, fields...)
}

// EmitError records an error-level event and appends the error text.
func EmitError(ctx context.Context, event string, err error, fields ...Field) {
	if err != nil {
		fields = append(fields, tracekit.Str("error", clip(err.Error(), 120)))
	}
	Emit(ctx, LevelError, event, fields...)
}

// TraceID returns the current span's trace id as a 0x-prefixed hex string.
func TraceID(ctx context.Context) string {
	span, ok := tracekit.SpanFromContext(ctx)
	if !ok || span.TraceID == 0 {
		return ""
	}
	return "0x" + strconv.FormatUint(span.TraceID, 16)
}

// Middleware emits request start/end/error events, records panics, and returns
// the trace id in X-Trace-ID. It is a passthrough before tracing is initialized.
func Middleware(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tracekit.Default() == nil {
			next.ServeHTTP(w, r)
			return
		}
		ctx, _ := Start(r.Context(), "http.request")
		defer End(ctx)
		if id := TraceID(ctx); id != "" {
			w.Header().Set("X-Trace-ID", id)
		}
		rec := &responseRecorder{ResponseWriter: w}
		start := time.Now()
		method := r.Method
		path := clip(r.URL.Path, 120)
		Emit(ctx, LevelInfo, "http.request.start",
			Str("method", method),
			Str("path", path),
			Str("remote", clip(r.RemoteAddr, 80)),
		)
		defer func() {
			if recovered := recover(); recovered != nil {
				Emit(ctx, LevelError, "http.request.panic",
					Str("method", method),
					Str("path", path),
					Str("panic", clip(fmt.Sprint(recovered), 120)),
				)
				panic(recovered)
			}
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			level := LevelInfo
			switch {
			case status >= http.StatusInternalServerError:
				level = LevelError
			case status >= http.StatusBadRequest:
				level = LevelWarn
			}
			Emit(ctx, level, "http.request.end",
				Str("method", method),
				Str("path", path),
				Int("status", int64(status)),
				Int("bytes", rec.bytes),
				Dur("dur", time.Since(start)),
			)
		}()
		next.ServeHTTP(rec, r)
	})
}

type responseRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
	wrote  bool
}

func (r *responseRecorder) WriteHeader(code int) {
	if r.wrote {
		return
	}
	r.status = code
	r.wrote = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *responseRecorder) Write(body []byte) (int, error) {
	if !r.wrote {
		r.WriteHeader(http.StatusOK)
	}
	n, err := r.ResponseWriter.Write(body)
	r.bytes += int64(n)
	return n, err
}

// Flush preserves streaming handlers.
func (r *responseRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *responseRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func traceDisabled(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off", "0", "false", "no", "disabled":
		return true
	default:
		return false
	}
}

func clip(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
