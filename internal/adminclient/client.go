// Package adminclient is a small HTTP-over-Unix-socket client for the local
// certwarden admin API. It is used by the management commands in
// cmd/warden-server so operators never need curl to script routine changes.
package adminclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// DefaultSocketPath matches the server's default data directory layout.
const DefaultSocketPath = "/var/lib/certwarden/admin.sock"

const maxResponseBytes = 4 << 20

// APIError is a structured non-2xx response from the admin API.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	RequestID  string
}

func (e *APIError) Error() string {
	if e == nil {
		return "admin API error"
	}
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	if e.Code != "" {
		msg = e.Code + ": " + msg
	}
	return fmt.Sprintf("admin API returned %d (%s)", e.StatusCode, msg)
}

// Client sends JSON requests to the admin Unix socket.
type Client struct {
	SocketPath string
	// Actor is sent as X-Admin-Actor so audit entries record the caller.
	Actor string
	// HTTPClient overrides the default Unix-socket client (tests only).
	HTTPClient *http.Client
}

// New builds a client for the given socket path. An empty path selects
// DefaultSocketPath.
func New(socketPath string) *Client {
	socketPath = strings.TrimSpace(socketPath)
	if socketPath == "" {
		socketPath = DefaultSocketPath
	}
	return &Client{SocketPath: socketPath}
}

func (c *Client) socketPath() string {
	if c == nil || strings.TrimSpace(c.SocketPath) == "" {
		return DefaultSocketPath
	}
	return c.SocketPath
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	socket := c.socketPath()
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
		DisableCompression: true,
	}
	return &http.Client{Transport: transport, Timeout: 60 * time.Second}
}

// Get calls GET path and decodes the JSON response into out when non-nil.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodGet, path, nil, out)
}

// Post calls POST path with an optional JSON body and decodes the response
// into out when non-nil.
func (c *Client) Post(ctx context.Context, path string, in, out any) error {
	return c.Do(ctx, http.MethodPost, path, in, out)
}

// Do performs one admin API request. Body input and output are JSON encoded;
// out may be nil for no-content responses.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if path == "" || path[0] != '/' {
		path = "/" + path
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("adminclient: encode request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://unix"+path, body)
	if err != nil {
		return fmt.Errorf("adminclient: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c != nil && strings.TrimSpace(c.Actor) != "" {
		req.Header.Set("X-Admin-Actor", strings.TrimSpace(c.Actor))
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("admin socket %s: %w", c.socketPath(), err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("adminclient: read response: %w", err)
	}
	if len(raw) > maxResponseBytes {
		return errors.New("adminclient: response exceeds 4 MiB limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeAPIError(resp.StatusCode, raw)
	}
	if out == nil || resp.StatusCode == http.StatusNoContent || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("adminclient: decode response: %w", err)
	}
	return nil
}

func decodeAPIError(status int, raw []byte) error {
	var envelope struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	apiErr := &APIError{StatusCode: status}
	if err := json.Unmarshal(raw, &envelope); err == nil && (envelope.Error.Code != "" || envelope.Error.Message != "") {
		apiErr.Code = envelope.Error.Code
		apiErr.Message = envelope.Error.Message
		apiErr.RequestID = envelope.Error.RequestID
		return apiErr
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > 200 {
		text = text[:200] + "..."
	}
	if text == "" {
		text = http.StatusText(status)
	}
	apiErr.Message = text
	return apiErr
}
