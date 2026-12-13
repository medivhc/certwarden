package inventory

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/dashboard"
	"github.com/medivhc/certwarden/internal/model"
)

type fakeSource struct {
	statusCounts map[string]int
	certs        []*model.Certificate
	reports      []*model.AgentReport
	err          error
}

func (f *fakeSource) CertificateStatusCounts(context.Context) (map[string]int, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.statusCounts, nil
}

func (f *fakeSource) ListCertificateExpiry(context.Context) ([]*model.Certificate, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.certs, nil
}

func (f *fakeSource) ListReports(context.Context, string) ([]*model.AgentReport, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.reports, nil
}

type fakeMetrics struct {
	totals   map[string]int
	expiries map[string]float64
	states   map[string]int
	drift    int
}

func newFakeMetrics() *fakeMetrics {
	return &fakeMetrics{totals: map[string]int{}, states: map[string]int{}}
}

func (m *fakeMetrics) SetCertificateTotal(status string, total int) {
	m.totals[status] = total
}

func (m *fakeMetrics) SetCertificateExpiries(byDomain map[string]float64) {
	m.expiries = byDomain
}

func (m *fakeMetrics) SetDashboardCertificateState(state string, total int) {
	m.states[state] = total
}

func (m *fakeMetrics) SetDashboardDrift(total int) {
	m.drift = total
}

func fixture(now time.Time) *fakeSource {
	return &fakeSource{
		statusCounts: map[string]int{"active": 4, "revoked": 1, "expired": 0},
		certs: []*model.Certificate{
			{ID: "cert_ok", PrimaryDomain: "ok.example.com", NotAfter: now.Add(100 * 24 * time.Hour), Status: model.CertificateActive, CurrentVersion: 2, FingerprintSHA256: "aa"},
			{ID: "cert_warn", PrimaryDomain: "warn.example.com", NotAfter: now.Add(30 * 24 * time.Hour), Status: model.CertificateActive, CurrentVersion: 1, FingerprintSHA256: "bb"},
			{ID: "cert_crit", PrimaryDomain: "crit.example.com", NotAfter: now.Add(7 * 24 * time.Hour), Status: model.CertificateActive, CurrentVersion: 3, FingerprintSHA256: "cc"},
			{ID: "cert_expired", PrimaryDomain: "expired.example.com", NotAfter: now.Add(-time.Hour), Status: model.CertificateActive, CurrentVersion: 1, FingerprintSHA256: "dd"},
			{ID: "cert_revoked", PrimaryDomain: "revoked.example.com", NotAfter: now.Add(90 * 24 * time.Hour), Status: model.CertificateRevoked, CurrentVersion: 1, FingerprintSHA256: "ee"},
		},
		reports: []*model.AgentReport{
			{AgentID: "agt_a", CertificateID: "cert_ok", Version: 2, FingerprintSHA256: "aa"},
			{AgentID: "agt_a", CertificateID: "cert_crit", Version: 1, FingerprintSHA256: "stale"},
			{AgentID: "agt_b", CertificateID: "cert_revoked", Version: 1, FingerprintSHA256: "ee"},
		},
	}
}

func TestRefreshProjectsDashboardStateAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	source := fixture(now)
	metrics := newFakeMetrics()
	summary, err := Refresh(context.Background(), source, metrics, now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	wantStates := map[string]int{
		dashboard.StateOK:       1,
		dashboard.StateWarning:  1,
		dashboard.StateCritical: 1,
		dashboard.StateExpired:  1,
		dashboard.StateRevoked:  1,
	}
	for state, want := range wantStates {
		if summary.States[state] != want || metrics.states[state] != want {
			t.Errorf("%s = summary %d / metrics %d, want %d", state, summary.States[state], metrics.states[state], want)
		}
	}
	if summary.Total != 5 || summary.Drift != 1 || metrics.drift != 1 {
		t.Fatalf("total/drift = %d/%d, metrics drift %d", summary.Total, summary.Drift, metrics.drift)
	}
	if metrics.totals["active"] != 4 || metrics.totals["revoked"] != 1 {
		t.Fatalf("lifecycle totals = %v", metrics.totals)
	}
	if _, ok := metrics.expiries["revoked.example.com"]; ok {
		t.Fatalf("revoked certificate leaked into expiry series: %v", metrics.expiries)
	}
	if len(metrics.expiries) != 4 {
		t.Fatalf("expiry series = %v", metrics.expiries)
	}
	if got := metrics.expiries["ok.example.com"]; math.Abs(got-100*24*3600) > 1 {
		t.Fatalf("ok expiry seconds = %f", got)
	}
	if got := metrics.expiries["expired.example.com"]; got >= 0 {
		t.Fatalf("expired expiry seconds = %f, want negative", got)
	}
}

func TestRefreshReplacesStaleSeries(t *testing.T) {
	now := time.Now().UTC()
	metrics := newFakeMetrics()
	if _, err := Refresh(context.Background(), fixture(now), metrics, now, dashboard.Thresholds{}); err != nil {
		t.Fatalf("first Refresh: %v", err)
	}
	if len(metrics.expiries) == 0 {
		t.Fatal("first refresh produced no series")
	}
	empty := &fakeSource{statusCounts: map[string]int{}, certs: nil, reports: nil}
	summary, err := Refresh(context.Background(), empty, metrics, now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("second Refresh: %v", err)
	}
	if len(metrics.expiries) != 0 {
		t.Fatalf("stale expiry series survived: %v", metrics.expiries)
	}
	if summary.Total != 0 || metrics.drift != 0 {
		t.Fatalf("empty refresh total/drift = %d/%d", summary.Total, metrics.drift)
	}
	for state, total := range metrics.states {
		if total != 0 {
			t.Errorf("state %s = %d, want zero", state, total)
		}
	}
}

func TestRefreshMatchesDashboardSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	source := fixture(now)
	summary, err := Refresh(context.Background(), source, newFakeMetrics(), now, dashboard.Thresholds{})
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	snapshot, err := dashboard.NewService(&dashboardSource{source}).Build(context.Background(), now)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if snapshot.Summary.Total != summary.Total ||
		snapshot.Summary.OK != summary.States[dashboard.StateOK] ||
		snapshot.Summary.Warning != summary.States[dashboard.StateWarning] ||
		snapshot.Summary.Critical != summary.States[dashboard.StateCritical] ||
		snapshot.Summary.Expired != summary.States[dashboard.StateExpired] ||
		snapshot.Summary.Revoked != summary.States[dashboard.StateRevoked] ||
		snapshot.Summary.Drift != summary.Drift {
		t.Fatalf("snapshot summary %+v does not match inventory %+v", snapshot.Summary, summary)
	}
	for _, row := range snapshot.Certificates {
		if row.State == dashboard.StateRevoked {
			continue
		}
		seconds, ok := summary.Expiries[row.PrimaryDomain]
		if !ok {
			t.Errorf("%s missing from expiry series", row.PrimaryDomain)
			continue
		}
		wantDays := row.DaysLeft
		if days := int(math.Ceil(seconds / 86400)); days != wantDays {
			t.Errorf("%s days_left page=%d metric=%d (%.1fs)", row.PrimaryDomain, wantDays, days, seconds)
		}
	}
}

type dashboardSource struct {
	source *fakeSource
}

func (d *dashboardSource) ListCertificates(context.Context) ([]*model.Certificate, error) {
	return d.source.certs, nil
}

func (d *dashboardSource) ListCertificateNames(context.Context, string) ([]string, error) {
	return nil, nil
}

func (d *dashboardSource) ListAgents(context.Context) ([]*model.Agent, error) {
	return nil, nil
}

func (d *dashboardSource) ListRenewals(context.Context, string) ([]*model.Renewal, error) {
	return nil, nil
}

func (d *dashboardSource) ListReports(context.Context, string) ([]*model.AgentReport, error) {
	return d.source.reports, nil
}
