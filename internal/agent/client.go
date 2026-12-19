package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// ErrNotModified signals that the cached bundle is still current.
var ErrNotModified = errors.New("agent: bundle not modified")

// HTTPError is a decoded server API error.
type HTTPError struct {
	StatusCode int
	Code       protocol.ErrorCode
	Message    string
}

func (e *HTTPError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code == "" {
		return fmt.Sprintf("agent: server returned %d", e.StatusCode)
	}
	return fmt.Sprintf("agent: server %d %s: %s", e.StatusCode, e.Code, e.Message)
}

// Client is the HTTP DistributionClient.
type Client struct {
	cfg           config.AgentConfig
	http          *http.Client
	agentID       string
	accessToken   string
	accessExpires time.Time
	signing       ed25519.PrivateKey
	now           func() time.Time
	retryAttempts int
	retryBase     time.Duration
	retryMax      time.Duration
	sleep         func(context.Context, time.Duration) error
}

// NewClient constructs a distribution client.
func NewClient(cfg config.AgentConfig) *Client {
	timeout := 30 * time.Second
	if cfg.HTTPTimeout != "" {
		if parsed, err := time.ParseDuration(cfg.HTTPTimeout); err == nil && parsed > 0 {
			timeout = parsed
		}
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.TLS.ServerName}
	if cfg.TLS.CAFile != "" {
		if data, err := os.ReadFile(cfg.TLS.CAFile); err == nil {
			pool := x509.NewCertPool()
			if pool.AppendCertsFromPEM(data) {
				tlsConfig.RootCAs = pool
			}
		}
	}
	if pin := normalizePin(cfg.TLS.PinSHA256); pin != "" {
		// Custom verification must not be bypassed by a resumed session from
		// a previous, unpinned configuration.
		tlsConfig.SessionTicketsDisabled = true
		tlsConfig.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("agent: server sent no certificate")
			}
			sum := sha256.Sum256(rawCerts[0])
			if !strings.EqualFold(hex.EncodeToString(sum[:]), pin) {
				return fmt.Errorf("agent: server certificate pin mismatch")
			}
			return nil
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConfig
	return &Client{
		cfg:           cfg,
		http:          &http.Client{Timeout: timeout, Transport: transport},
		now:           time.Now,
		retryAttempts: 2,
		retryBase:     500 * time.Millisecond,
		retryMax:      5 * time.Second,
	}
}

// SetRetryPolicy controls idempotent GET retries used on weak or mobile
// networks. attempts is the number of extra attempts after the first one.
func (c *Client) SetRetryPolicy(attempts int, base, max time.Duration) {
	if attempts < 0 {
		attempts = 0
	}
	if base <= 0 {
		base = 500 * time.Millisecond
	}
	if max < base {
		max = base
	}
	c.retryAttempts = attempts
	c.retryBase = base
	c.retryMax = max
}

func (c *Client) setSleepForTest(sleep func(context.Context, time.Duration) error) {
	c.sleep = sleep
}

// SetSession installs the access token and PoP signing key.
func (c *Client) SetSession(agentID, accessToken string, signing ed25519.PrivateKey, expires time.Time) {
	c.agentID = agentID
	c.accessToken = accessToken
	c.signing = signing
	c.accessExpires = expires
}

// SetClock is primarily useful for deterministic tests.
func (c *Client) SetClock(now func() time.Time) {
	if now != nil {
		c.now = now
	}
}

// HasValidAccess reports whether the in-memory access token is still usable.
func (c *Client) HasValidAccess(now time.Time) bool {
	return c.accessToken != "" && now.Before(c.accessExpires.Add(-30*time.Second))
}

// Enroll implements DistributionClient.
func (c *Client) Enroll(ctx context.Context, req protocol.EnrollRequest) (*protocol.EnrollResponse, error) {
	var resp protocol.EnrollResponse
	if err := c.do(ctx, http.MethodPost, "/v1/agent/enroll", req, &resp, false, nil); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Refresh implements DistributionClient.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (*protocol.RefreshResponse, error) {
	var resp protocol.RefreshResponse
	if err := c.do(ctx, http.MethodPost, "/v1/agent/token/refresh", protocol.RefreshRequest{RefreshToken: refreshToken}, &resp, false, nil); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ListCertificates implements DistributionClient.
func (c *Client) ListCertificates(ctx context.Context, domain string) ([]protocol.CertificateMeta, error) {
	path := "/v1/agent/certificates"
	if domain != "" {
		path += "?domain=" + url.QueryEscape(domain)
	}
	var resp protocol.CertificateList
	if err := c.do(ctx, http.MethodGet, path, nil, &resp, true, nil); err != nil {
		return nil, err
	}
	return resp.Certificates, nil
}

// FetchBundle implements DistributionClient.
func (c *Client) FetchBundle(ctx context.Context, certID, etag string) (*protocol.Bundle, string, error) {
	headers := map[string]string{}
	if etag != "" {
		headers["If-None-Match"] = etag
	}
	var bundle protocol.Bundle
	respHeaders, err := c.doWithHeaders(ctx, http.MethodGet, "/v1/agent/certificates/"+url.PathEscape(certID)+"/bundle", nil, &bundle, true, headers)
	if errors.Is(err, ErrNotModified) {
		return nil, headerETag(respHeaders, etag), ErrNotModified
	}
	if err != nil {
		return nil, "", err
	}
	return &bundle, headerETag(respHeaders, etag), nil
}

// Report implements DistributionClient.
func (c *Client) Report(ctx context.Context, report protocol.AgentReport) error {
	return c.do(ctx, http.MethodPost, "/v1/agent/reports", report, nil, true, nil)
}

// RequestRenewal implements DistributionClient.
func (c *Client) RequestRenewal(ctx context.Context, certID string, daysLeft int) error {
	req := protocol.RenewRequest{Reason: "agent: certificate is close to expiry", DaysLeft: daysLeft}
	return c.do(ctx, http.MethodPost, "/v1/agent/certificates/"+url.PathEscape(certID)+"/renew-request", req, nil, true, nil)
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any, authenticated bool, headers map[string]string) error {
	_, err := c.doWithHeaders(ctx, method, path, body, out, authenticated, headers)
	return err
}

func (c *Client) doWithHeaders(ctx context.Context, method, path string, body any, out any, authenticated bool, headers map[string]string) (http.Header, error) {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("agent: encode request: %w", err)
		}
	}
	endpoints := []string{strings.TrimRight(c.cfg.ServerURL, "/")}
	// Fallback is only an escape hatch for idempotent reads. Replaying a POST
	// (one-time enroll token, refresh rotation, report, renewal request) on
	// another endpoint could duplicate side effects, so non-idempotent methods
	// stay on the primary endpoint and are retried by the next sync loop.
	if idempotentMethod(method) && c.cfg.FallbackURL != "" && strings.TrimRight(c.cfg.FallbackURL, "/") != endpoints[0] {
		endpoints = append(endpoints, strings.TrimRight(c.cfg.FallbackURL, "/"))
	}
	var lastErr error
	for _, base := range endpoints {
		attempts := 1
		if method == http.MethodGet || method == http.MethodHead {
			attempts += c.retryAttempts
		}
		for attempt := 0; attempt < attempts; attempt++ {
			req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(payload))
			if err != nil {
				return nil, fmt.Errorf("agent: build request: %w", err)
			}
			req.Header.Set("Accept", "application/json")
			if payload != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			for name, value := range headers {
				req.Header.Set(name, value)
			}
			if authenticated {
				if c.accessToken == "" || len(c.signing) != ed25519.PrivateKeySize {
					return nil, fmt.Errorf("agent: no active session; enroll first")
				}
				req.Header.Set("Authorization", "Bearer "+c.accessToken)
				if err := auth.SignRequest(req, c.agentID, c.signing, payload, c.now().UTC()); err != nil {
					return nil, err
				}
			}
			resp, err := c.http.Do(req)
			if err != nil {
				lastErr = fmt.Errorf("agent: %s %s: %w", method, path, err)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if attempt+1 < attempts {
					if waitErr := c.retryWait(ctx, attempt); waitErr != nil {
						return nil, waitErr
					}
					continue
				}
				break
			}
			if retryableStatus(resp.StatusCode) {
				_ = resp.Body.Close()
				lastErr = &HTTPError{StatusCode: resp.StatusCode, Message: "transient server error"}
				if attempt+1 < attempts {
					if waitErr := c.retryWait(ctx, attempt); waitErr != nil {
						return nil, waitErr
					}
					continue
				}
				// Retries for this endpoint are exhausted. Break so an
				// idempotent GET/HEAD can try fallback_url, if configured.
				break
			}
			err = decodeResponse(resp, out)
			_ = resp.Body.Close()
			if err != nil {
				return resp.Header, err
			}
			return resp.Header, nil
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("agent: no server endpoint configured")
	}
	return nil, lastErr
}

func idempotentMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || (status >= 500 && status <= 599)
}

func (c *Client) retryWait(ctx context.Context, attempt int) error {
	delay := c.retryBase
	for i := 0; i < attempt && delay < c.retryMax; i++ {
		delay *= 2
	}
	if delay > c.retryMax {
		delay = c.retryMax
	}
	if jitter := delay / 4; jitter > 0 {
		// #nosec G404 -- randomness is used only for retry and sync jitter
		delay += time.Duration(rand.Int63n(int64(jitter) + 1))
	}
	if c.sleep != nil {
		return c.sleep(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func decodeResponse(resp *http.Response, out any) error {
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("agent: read response: %w", err)
	}
	if resp.StatusCode == http.StatusNotModified {
		return ErrNotModified
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var envelope struct {
			Error protocol.APIError `json:"error"`
		}
		if len(data) > 0 && json.Unmarshal(data, &envelope) == nil && envelope.Error.Code != "" {
			return &HTTPError{StatusCode: resp.StatusCode, Code: envelope.Error.Code, Message: envelope.Error.Message}
		}
		return &HTTPError{StatusCode: resp.StatusCode, Message: strings.TrimSpace(string(data))}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("agent: decode response: %w", err)
	}
	return nil
}

func normalizePin(pin string) string {
	pin = strings.ToLower(strings.TrimSpace(pin))
	pin = strings.TrimPrefix(pin, "sha256:")
	pin = strings.ReplaceAll(pin, ":", "")
	return pin
}

func headerETag(headers http.Header, fallback string) string {
	if headers != nil {
		if value := headers.Get("ETag"); value != "" {
			return value
		}
	}
	return fallback
}
