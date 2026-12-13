package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/medivhc/certwarden/pkg/protocol"
)

type fakeDashboardPublisher struct {
	calls    int
	snapshot *protocol.Snapshot
	err      error
}

func (f *fakeDashboardPublisher) Publish(context.Context) (*protocol.Snapshot, error) {
	f.calls++
	return f.snapshot, f.err
}

func TestAdminPublishDashboard(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	publisher := &fakeDashboardPublisher{snapshot: &protocol.Snapshot{
		GeneratedAt:  now,
		Certificates: []protocol.CertRow{},
		Agents:       []protocol.AgentRow{},
	}}
	admin := NewAdminAPI(nil)
	admin.Dashboard = publisher
	recorder := httptest.NewRecorder()
	admin.Routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/admin/dashboard/publish", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if publisher.calls != 1 {
		t.Fatalf("publish calls = %d", publisher.calls)
	}
	var got protocol.Snapshot
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.GeneratedAt.Equal(now) {
		t.Fatalf("generated_at = %s", got.GeneratedAt)
	}
}

func TestAdminPublishDashboardNotConfigured(t *testing.T) {
	admin := NewAdminAPI(nil)
	recorder := httptest.NewRecorder()
	admin.Routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/admin/dashboard/publish", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", recorder.Code)
	}
}

func TestAdminPublishDashboardFailure(t *testing.T) {
	admin := NewAdminAPI(nil)
	admin.Dashboard = &fakeDashboardPublisher{err: errors.New("disk full")}
	recorder := httptest.NewRecorder()
	admin.Routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v1/admin/dashboard/publish", nil))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
}
