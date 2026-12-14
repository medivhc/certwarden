// Package health implements dependency-aware readiness checks for the
// certwarden HTTP API.
//
// /healthz is a pure liveness probe: it only reports that the process is
// running. /readyz must not return 200 until every critical dependency (for
// example SQLite and the master key) is usable. Check errors are returned as
// short text, never as secrets or raw upstream responses.
package health

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Status is the aggregate readiness state.
type Status string

const (
	StatusReady    Status = "ready"
	StatusNotReady Status = "not_ready"
)

// Result statuses reported for one dependency check.
const (
	ResultOK    = "ok"
	ResultError = "error"
)

// ResultStatuses lists the closed set of HealthCheckResult.status values.
var ResultStatuses = []string{ResultOK, ResultError}

// Statuses lists the aggregate readiness states.
var Statuses = []Status{StatusReady, StatusNotReady}

// Result is one dependency check result.
type Result struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Critical   bool   `json:"critical"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// Response is the /readyz JSON body.
type Response struct {
	Status        Status    `json:"status"`
	Time          time.Time `json:"time"`
	UptimeSeconds int64     `json:"uptime_seconds"`
	Checks        []Result  `json:"checks"`
}

// Check is one named dependency probe. Critical checks fail the aggregate
// readiness response; non-critical checks are informational.
type Check struct {
	Name     string
	Critical bool
	Check    func(context.Context) error
}

// Checker runs readiness checks with a per-check timeout.
type Checker struct {
	mu       sync.RWMutex
	checks   []Check
	timeout  time.Duration
	now      func() time.Time
	started  time.Time
	observer func(Status)
}

// NewChecker constructs a checker. Zero checks means the process is ready as
// soon as the endpoint is reachable.
func NewChecker(checks ...Check) *Checker {
	now := time.Now
	return &Checker{
		checks:  append([]Check(nil), checks...),
		timeout: 5 * time.Second,
		now:     now,
		started: now().UTC(),
	}
}

// Add appends a check. It is safe to call during setup, before serving.
func (c *Checker) Add(name string, critical bool, fn func(context.Context) error) {
	if c == nil || fn == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checks = append(c.checks, Check{Name: name, Critical: critical, Check: fn})
}

// SetTimeout changes the per-check timeout. Non-positive values restore the
// default of five seconds.
func (c *Checker) SetTimeout(timeout time.Duration) {
	if c == nil {
		return
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	c.mu.Lock()
	c.timeout = timeout
	c.mu.Unlock()
}

// SetClock is primarily useful for deterministic tests.
func (c *Checker) SetClock(now func() time.Time) {
	if c == nil || now == nil {
		return
	}
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

// SetObserver installs a callback for the aggregate status of every Check.
// serve uses it to emit certwarden_health_checks_total without parsing the
// readiness JSON. Passing nil removes the observer. A panicking observer is
// recovered so a metrics sink cannot break readiness.
func (c *Checker) SetObserver(observer func(Status)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.observer = observer
	c.mu.Unlock()
}

// Check runs every probe and returns the aggregate response. It never panics.
func (c *Checker) Check(ctx context.Context) Response {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.RLock()
	checks := append([]Check(nil), c.checks...)
	timeout := c.timeout
	nowFn := c.now
	started := c.started
	observer := c.observer
	c.mu.RUnlock()
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	resp := Response{
		Status:        StatusReady,
		Time:          now,
		UptimeSeconds: int64(now.Sub(started).Seconds()),
		Checks:        make([]Result, 0, len(checks)),
	}
	for _, check := range checks {
		result := runCheck(ctx, check, timeout)
		if check.Critical && result.Status != ResultOK {
			resp.Status = StatusNotReady
		}
		resp.Checks = append(resp.Checks, result)
	}
	if observer != nil {
		notifyObserver(observer, resp.Status)
	}
	return resp
}

// notifyObserver isolates readiness from a faulty metrics sink.
func notifyObserver(observer func(Status), status Status) {
	defer func() { _ = recover() }()
	observer(status)
}

func runCheck(ctx context.Context, check Check, timeout time.Duration) (result Result) {
	result = Result{Name: check.Name, Status: ResultOK, Critical: check.Critical}
	if check.Check == nil {
		result.Status = ResultError
		result.Error = "check is not configured"
		return result
	}
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	defer func() {
		result.DurationMS = time.Since(start).Milliseconds()
		if recovered := recover(); recovered != nil {
			result.Status = ResultError
			result.Error = fmt.Sprintf("check panicked: %v", recovered)
		}
	}()
	if err := check.Check(checkCtx); err != nil {
		if checkCtx.Err() != nil && checkCtx.Err() != context.Canceled {
			result.Status = ResultError
			result.Error = "check timed out"
			return result
		}
		result.Status = ResultError
		result.Error = err.Error()
	}
	return result
}

// Ready reports whether every critical check passed.
func (c *Checker) Ready(ctx context.Context) (bool, Response) {
	resp := c.Check(ctx)
	return resp.Status == StatusReady, resp
}

// ServeHTTP writes the readiness response as JSON. Critical failures return
// 503; success returns 200.
func (c *Checker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	status, resp := true, Response{Status: StatusReady, Time: time.Now().UTC(), Checks: []Result{}}
	if c != nil {
		status, resp = c.Ready(r.Context())
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	code := http.StatusOK
	if !status {
		code = http.StatusServiceUnavailable
	}
	w.WriteHeader(code)
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// StorePing adapts a Store-like object with Ping(ctx) to a readiness check.
func StorePing(store interface{ Ping(context.Context) error }) Check {
	return Check{
		Name:     "database",
		Critical: true,
		Check: func(ctx context.Context) error {
			if store == nil {
				return fmt.Errorf("database is not configured")
			}
			return store.Ping(ctx)
		},
	}
}

// FileReadable verifies that an important file (for example the master key) can
// be opened without disclosing its contents.
func FileReadable(name, path string, open func(string) ([]byte, error)) Check {
	return Check{
		Name:     name,
		Critical: true,
		Check: func(context.Context) error {
			if open == nil {
				return fmt.Errorf("%s: file reader is not configured", name)
			}
			if path == "" {
				return fmt.Errorf("%s: path is not configured", name)
			}
			if _, err := open(path); err != nil {
				return fmt.Errorf("%s: %v", name, err)
			}
			return nil
		},
	}
}

// HTTPReachable verifies that an HTTP endpoint responds. It treats any response
// below 500 as reachable: an ACME directory may briefly return 4xx while the
// operator fixes credentials, which should not mask that the host is up.
func HTTPReachable(name, url string, client *http.Client) Check {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return Check{
		Name:     name,
		Critical: true,
		Check: func(ctx context.Context) error {
			if url == "" {
				return fmt.Errorf("%s: URL is not configured", name)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return fmt.Errorf("%s: %v", name, err)
			}
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("%s: %v", name, err)
			}
			defer resp.Body.Close()
			if resp.StatusCode >= 500 {
				return fmt.Errorf("%s: upstream returned %s", name, resp.Status)
			}
			return nil
		},
	}
}
