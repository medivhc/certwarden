package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type fakeData struct {
	certs   []*model.Certificate
	agents  []*model.Agent
	names   map[string][]string
	renews  map[string][]*model.Renewal
	reports []*model.AgentReport
	err     error
}

func (f *fakeData) ListCertificates(context.Context) ([]*model.Certificate, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.certs, nil
}

func (f *fakeData) ListCertificateNames(_ context.Context, id string) ([]string, error) {
	return f.names[id], nil
}

func (f *fakeData) ListAgents(context.Context) ([]*model.Agent, error) {
	return f.agents, nil
}

func (f *fakeData) ListRenewals(_ context.Context, id string) ([]*model.Renewal, error) {
	return f.renews[id], nil
}

func (f *fakeData) ListReports(context.Context, string) ([]*model.AgentReport, error) {
	return f.reports, nil
}

func dashboardFixture(now time.Time) *fakeData {
	return &fakeData{
		certs: []*model.Certificate{
			{ID: "cert_ok", PrimaryDomain: "ok.example.com", Issuer: "Test CA", NotAfter: now.Add(100 * 24 * time.Hour), Status: model.CertificateActive, CurrentVersion: 2, FingerprintSHA256: "aa"},
			{ID: "cert_warn", PrimaryDomain: "warn.example.com", Issuer: "Test CA", NotAfter: now.Add(30 * 24 * time.Hour), Status: model.CertificateActive, CurrentVersion: 1, FingerprintSHA256: "bb"},
			{ID: "cert_warn_partial", PrimaryDomain: "warn-partial.example.com", Issuer: "Test CA", NotAfter: now.Add(29*24*time.Hour + time.Hour), Status: model.CertificateActive, CurrentVersion: 1},
			{ID: "cert_crit", PrimaryDomain: "crit.example.com", Issuer: "Test CA", NotAfter: now.Add(7 * 24 * time.Hour), Status: model.CertificateActive, CurrentVersion: 3, FingerprintSHA256: "cc"},
			{ID: "cert_almost_crit", PrimaryDomain: "almost.example.com", Issuer: "Test CA", NotAfter: now.Add(7*24*time.Hour + time.Hour), Status: model.CertificateActive, CurrentVersion: 1},
			{ID: "cert_expired", PrimaryDomain: "expired.example.com", Issuer: "Test CA", NotAfter: now.Add(-time.Hour), Status: model.CertificateActive, CurrentVersion: 1},
			{ID: "cert_revoked", PrimaryDomain: "revoked.example.com", Issuer: "Test CA", NotAfter: now.Add(90 * 24 * time.Hour), Status: model.CertificateRevoked, CurrentVersion: 1},
		},
		agents: []*model.Agent{
			{ID: "agt_a", Name: "alpha", Version: "1.2.3"},
			{ID: "agt_b", Name: "beta", Version: "1.2.3"},
		},
		names: map[string][]string{
			"cert_ok": {"ok.example.com", "www.ok.example.com"},
		},
		renews: map[string][]*model.Renewal{
			"cert_ok": {
				{ID: "ren_new", Trigger: model.RenewalTriggerScheduler, Status: model.RenewalSucceeded, ScheduledAt: now.Add(-2 * time.Hour), CreatedAt: now.Add(-3 * time.Hour)},
				{ID: "ren_old", Trigger: model.RenewalTriggerManual, Status: model.RenewalFailed, ScheduledAt: now.Add(-72 * time.Hour), CreatedAt: now.Add(-73 * time.Hour)},
			},
		},
		reports: []*model.AgentReport{
			{AgentID: "agt_a", CertificateID: "cert_ok", Version: 2, FingerprintSHA256: "aa", LastSeenAt: now.Add(-time.Minute), ReloadStatus: "ok"},
			{AgentID: "agt_a", CertificateID: "cert_crit", Version: 1, FingerprintSHA256: "stale", LastSeenAt: now.Add(-time.Hour), ReloadStatus: "failed", ReloadError: "reload failed"},
			{AgentID: "agt_b", CertificateID: "cert_warn", Version: 1, FingerprintSHA256: "bb", LastSeenAt: now.Add(-2 * time.Minute), ReloadStatus: "ok"},
		},
	}
}

func TestBuildSnapshotStatesAndBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	svc := NewService(dashboardFixture(now))
	svc.SetClock(func() time.Time { return now })
	snapshot, err := svc.Build(context.Background(), now)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	states := make(map[string]protocol.CertRow, len(snapshot.Certificates))
	for _, row := range snapshot.Certificates {
		states[row.ID] = row
	}
	want := map[string]struct {
		state string
		days  int
	}{
		"cert_ok":           {StateOK, 100},
		"cert_warn":         {StateWarning, 30},
		"cert_warn_partial": {StateWarning, 30},
		"cert_crit":         {StateCritical, 7},
		"cert_almost_crit":  {StateWarning, 8},
		"cert_expired":      {StateExpired, 0},
		"cert_revoked":      {StateRevoked, 90},
	}
	for id, expected := range want {
		row, ok := states[id]
		if !ok {
			t.Fatalf("missing row %s", id)
		}
		if row.State != expected.state || row.DaysLeft != expected.days {
			t.Errorf("%s state/days = %s/%d, want %s/%d", id, row.State, row.DaysLeft, expected.state, expected.days)
		}
	}
	if snapshot.Summary.Total != 7 || snapshot.Summary.OK != 1 || snapshot.Summary.Warning != 3 ||
		snapshot.Summary.Critical != 1 || snapshot.Summary.Expired != 1 || snapshot.Summary.Revoked != 1 ||
		snapshot.Summary.Drift != 1 {
		t.Fatalf("summary = %+v", snapshot.Summary)
	}

	okRow := states["cert_ok"]
	if len(okRow.Names) != 2 || okRow.Names[1] != "www.ok.example.com" {
		t.Fatalf("names = %v", okRow.Names)
	}
	if okRow.LastRenewal == nil || okRow.LastRenewal.ID != "ren_new" || okRow.LastRenewal.Status != string(model.RenewalSucceeded) {
		t.Fatalf("last renewal = %+v", okRow.LastRenewal)
	}
	crit := states["cert_crit"]
	if len(crit.Agents) != 1 || !crit.Agents[0].Drift {
		t.Fatalf("crit agents = %+v, want drift", crit.Agents)
	}
	if crit.Agents[0].AgentName != "alpha" {
		t.Fatalf("agent name = %q", crit.Agents[0].AgentName)
	}
	// The row without explicit names falls back to the primary domain.
	if names := states["cert_warn"].Names; len(names) != 1 || names[0] != "warn.example.com" {
		t.Fatalf("fallback names = %v", names)
	}

	if len(snapshot.Agents) != 2 {
		t.Fatalf("agents = %+v", snapshot.Agents)
	}
	alpha := snapshot.Agents[0]
	if alpha.Name != "alpha" || alpha.InstalledCertificates != 2 || alpha.LastReloadStatus != "ok" {
		t.Fatalf("alpha row = %+v", alpha)
	}
	beta := snapshot.Agents[1]
	if beta.Name != "beta" || beta.InstalledCertificates != 1 || beta.LastReloadStatus != "ok" {
		t.Fatalf("beta row = %+v", beta)
	}
}

func TestBuildMissingDataSource(t *testing.T) {
	svc := NewService(nil)
	if _, err := svc.Build(context.Background(), time.Now()); err == nil {
		t.Fatal("Build with nil data source succeeded")
	}
	failing := &fakeData{err: errors.New("boom")}
	if _, err := NewService(failing).Build(context.Background(), time.Now()); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Build error = %v", err)
	}
}

func TestRenderIncludesAssetsAndJSON(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	svc := NewService(dashboardFixture(now))
	snapshot, err := svc.Build(context.Background(), now)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	files, err := svc.Render(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, name := range []string{"index.html", "styles.css", "app.js", "status.json"} {
		if len(files[name]) == 0 {
			t.Fatalf("%s is empty", name)
		}
	}
	var decoded protocol.Snapshot
	if err := json.Unmarshal(files["status.json"], &decoded); err != nil {
		t.Fatalf("status.json: %v", err)
	}
	if decoded.Summary.Total != 7 || len(decoded.Certificates) != 7 {
		t.Fatalf("decoded snapshot = %+v", decoded.Summary)
	}
	if !strings.Contains(string(files["app.js"]), "status.json") {
		t.Fatal("app.js does not reference status.json")
	}
	if _, err := svc.Render(context.Background(), nil); err == nil {
		t.Fatal("Render(nil) succeeded")
	}
}

func TestDirPublisherWritesAtomicFiles(t *testing.T) {
	dir := t.TempDir()
	publisher := NewDirPublisher(dir)
	files := map[string][]byte{"index.html": []byte("html"), "status.json": []byte("{}")}
	if err := publisher.Publish(context.Background(), files); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if err != nil || string(body) != "{}" {
		t.Fatalf("status.json = %q, %v", body, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}
	if err := publisher.Publish(context.Background(), map[string][]byte{"../escape": []byte("x")}); err == nil {
		t.Fatal("Publish accepted a traversal name")
	}
	if err := NewDirPublisher("").Publish(context.Background(), files); err == nil {
		t.Fatal("empty publisher directory succeeded")
	}
}

func TestNexusPublisherAppliesAnchorAndRunsCommit(t *testing.T) {
	dir := t.TempDir()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh not available")
	}
	publisher := NewNexusPageDirPublisher(dir, "team/certwarden",
		[]string{"/bin/sh", "-c", "pwd > commit.txt"}, time.Second)
	if err := publisher.Publish(context.Background(), map[string][]byte{"status.json": []byte("{}")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	target := filepath.Join(dir, "team", "certwarden")
	if _, err := os.Stat(filepath.Join(target, "status.json")); err != nil {
		t.Fatalf("status.json not published under anchor: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "commit.txt"))
	if err != nil {
		t.Fatalf("commit marker: %v", err)
	}
	if strings.TrimSpace(string(body)) != dir {
		t.Fatalf("commit ran in %q, want %q", strings.TrimSpace(string(body)), dir)
	}
	if err := NewNexusPageDirPublisher(dir, "../escape", nil, 0).Publish(context.Background(), map[string][]byte{"status.json": []byte("{}")}); err == nil {
		t.Fatal("anchor traversal succeeded")
	}
}

func TestMultiPublisherWritesEveryTarget(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	publisher := NewMultiPublisher(NewDirPublisher(first), nil, NewDirPublisher(second))
	if err := publisher.Publish(context.Background(), map[string][]byte{"status.json": []byte("{}")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	for _, dir := range []string{first, second} {
		if _, err := os.Stat(filepath.Join(dir, "status.json")); err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
	}
	broken := NewMultiPublisher(NewDirPublisher(first), NewDirPublisher(""))
	if err := broken.Publish(context.Background(), map[string][]byte{"status.json": []byte("{}")}); err == nil {
		t.Fatal("MultiPublisher hid a target failure")
	}
}

type failingPublisher struct{}

func (failingPublisher) Publish(context.Context, map[string][]byte) error {
	return errors.New("publish failed")
}

type fakeMetrics struct {
	results []string
}

func (m *fakeMetrics) ObserveDashboardPublish(result string) {
	m.results = append(m.results, result)
}

type staticBuilder struct {
	snapshot *protocol.Snapshot
	files    map[string][]byte
	err      error
}

func (b staticBuilder) Build(context.Context, time.Time) (*protocol.Snapshot, error) {
	return b.snapshot, b.err
}

func (b staticBuilder) Render(context.Context, *protocol.Snapshot) (map[string][]byte, error) {
	return b.files, b.err
}

func TestRefresherRecordsPublishResults(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	builder := staticBuilder{
		snapshot: &protocol.Snapshot{GeneratedAt: now},
		files:    map[string][]byte{"status.json": []byte("{}")},
	}
	metrics := &fakeMetrics{}
	refresher := NewRefresher(builder, NewDirPublisher(t.TempDir()))
	refresher.Metrics = metrics
	refresher.Now = func() time.Time { return now }
	snapshot, err := refresher.Publish(context.Background())
	if err != nil || snapshot == nil {
		t.Fatalf("Publish = %+v, %v", snapshot, err)
	}
	if len(metrics.results) != 1 || metrics.results[0] != "ok" {
		t.Fatalf("metrics = %v", metrics.results)
	}
	refresher.Publisher = failingPublisher{}
	if _, err := refresher.Publish(context.Background()); err == nil {
		t.Fatal("failing publisher returned nil error")
	}
	if len(metrics.results) != 2 || metrics.results[1] != "error" {
		t.Fatalf("metrics = %v", metrics.results)
	}
}

func TestEvaluateStatePrecedenceAndThresholdClamp(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		status     model.CertificateStatus
		notAfter   time.Time
		thresholds Thresholds
		wantState  string
		wantDays   int
	}{
		{"revoked wins even when expired", model.CertificateRevoked, now.Add(-time.Hour), Thresholds{}, StateRevoked, 0},
		{"stored expired keeps state", model.CertificateExpired, now.Add(90 * 24 * time.Hour), Thresholds{}, StateExpired, 90},
		{"active past notAfter is expired", model.CertificateActive, now, Thresholds{}, StateExpired, 0},
		{"critical boundary is inclusive", model.CertificateActive, now.Add(7 * 24 * time.Hour), Thresholds{}, StateCritical, 7},
		{"warning boundary is inclusive", model.CertificateActive, now.Add(30 * 24 * time.Hour), Thresholds{}, StateWarning, 30},
		{"just beyond warning is ok", model.CertificateActive, now.Add(30*24*time.Hour + time.Second), Thresholds{}, StateOK, 31},
		{"critical above warning is clamped", model.CertificateActive, now.Add(10 * 24 * time.Hour), Thresholds{Warning: 30 * 24 * time.Hour, Critical: 60 * 24 * time.Hour}, StateCritical, 10},
		{"zero notAfter never classifies ok", model.CertificateActive, time.Time{}, Thresholds{}, StateCritical, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, days := Evaluate(tc.status, tc.notAfter, now, tc.thresholds)
			if state != tc.wantState || days != tc.wantDays {
				t.Fatalf("Evaluate = %s/%d, want %s/%d", state, days, tc.wantState, tc.wantDays)
			}
		})
	}
}

func TestThresholdsNormalizeDefaults(t *testing.T) {
	got := Thresholds{}.Normalize()
	if got.Warning != DefaultWarning || got.Critical != DefaultCritical {
		t.Fatalf("empty normalize = %+v", got)
	}
	got = Thresholds{Warning: 24 * time.Hour, Critical: 48 * time.Hour}.Normalize()
	if got.Critical != 24*time.Hour {
		t.Fatalf("critical clamp = %+v, want critical=warning", got)
	}
}

func TestBuildRedactsDomainsWhenEnabled(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	svc := NewService(dashboardFixture(now))
	svc.SetRedactDomains(true)
	snapshot, err := svc.Build(context.Background(), now)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	rows := make(map[string]protocol.CertRow, len(snapshot.Certificates))
	for _, row := range snapshot.Certificates {
		rows[row.ID] = row
	}
	okRow := rows["cert_ok"]
	if okRow.PrimaryDomain != "sha256:15a4e1e58decf2a1" {
		t.Fatalf("redacted primary_domain = %q", okRow.PrimaryDomain)
	}
	if len(okRow.Names) != 2 || okRow.Names[0] != "sha256:15a4e1e58decf2a1" || okRow.Names[1] != "sha256:5d5ede1ac11265c2" {
		t.Fatalf("redacted names = %v", okRow.Names)
	}
	if got := rows["cert_warn"].PrimaryDomain; got != "sha256:a5e6d3e54586b3e3" {
		t.Fatalf("fallback redacted primary_domain = %q", got)
	}
	files, err := svc.Render(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	status := string(files["status.json"])
	for _, plaintext := range []string{"ok.example.com", "www.ok.example.com", "warn.example.com", "crit.example.com", "expired.example.com", "revoked.example.com"} {
		if strings.Contains(status, plaintext) {
			t.Fatalf("status.json leaked plaintext domain %q:\n%s", plaintext, status)
		}
	}
	if !strings.Contains(status, `"redacted"`) && !strings.Contains(status, `sha256:`) {
		t.Fatalf("status.json has no hashed domains:\n%s", status)
	}

	again, err := svc.Build(context.Background(), now)
	if err != nil {
		t.Fatalf("second Build: %v", err)
	}
	for i := range snapshot.Certificates {
		if snapshot.Certificates[i].PrimaryDomain != again.Certificates[i].PrimaryDomain {
			t.Fatalf("hash for %s changed between builds", snapshot.Certificates[i].ID)
		}
	}

	if got := RedactDomain("  Example.COM "); got != "sha256:a379a6f6eeafb9a5" {
		t.Fatalf("RedactDomain did not normalize case/space: %q", got)
	}
	if got := RedactDomain("   "); got != "" {
		t.Fatalf("RedactDomain(blank) = %q, want empty", got)
	}
}

func TestBuildRedactionIsOptIn(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	svc := NewService(dashboardFixture(now))
	snapshot, err := svc.Build(context.Background(), now)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, row := range snapshot.Certificates {
		if strings.HasPrefix(row.PrimaryDomain, "sha256:") {
			t.Fatalf("default snapshot redacted %s unexpectedly", row.ID)
		}
	}
}
