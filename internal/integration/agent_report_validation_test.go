package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/agent"
	"github.com/medivhc/certwarden/internal/distribution"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func TestAgentReportRequiresContractFieldsAndVersionFingerprintMatch(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()
	client, _, enrolled := enrollAgent(t, env, "edge-report-validation", []string{"example.com", "*.example.com"})
	ctx := context.Background()
	cert := env.fixture.cert
	now := env.fixture.now

	valid := protocol.AgentReport{
		CertificateID:     cert.ID,
		Version:           cert.CurrentVersion,
		FingerprintSHA256: cert.FingerprintSHA256,
		InstalledAt:       now,
		ReloadStatus:      protocol.ReloadOK,
	}

	cases := []struct {
		name   string
		mutate func(*protocol.AgentReport)
		want   string
	}{
		{
			name:   "missing fingerprint",
			mutate: func(r *protocol.AgentReport) { r.FingerprintSHA256 = "   " },
			want:   "fingerprint_sha256 is required",
		},
		{
			name:   "missing installed_at",
			mutate: func(r *protocol.AgentReport) { r.InstalledAt = time.Time{} },
			want:   "installed_at is required",
		},
		{
			name:   "unknown version",
			mutate: func(r *protocol.AgentReport) { r.Version = cert.CurrentVersion + 99 },
			want:   "certificate version",
		},
		{
			name:   "fingerprint mismatch",
			mutate: func(r *protocol.AgentReport) { r.FingerprintSHA256 = "deadbeef" },
			want:   "does not match certificate version",
		},
		{
			name:   "non-positive version",
			mutate: func(r *protocol.AgentReport) { r.Version = 0 },
			want:   "version must be positive",
		},
		{
			name:   "invalid reload status",
			mutate: func(r *protocol.AgentReport) { r.ReloadStatus = "bogus" },
			want:   "unsupported reload_status",
		},
	}

	for _, tc := range cases {
		report := valid
		tc.mutate(&report)

		err := env.dist.RecordReport(ctx, enrolled.AgentID, report)
		if !errors.Is(err, distribution.ErrBadRequest) {
			t.Fatalf("%s: RecordReport error = %v, want ErrBadRequest", tc.name, err)
		}

		err = client.Report(ctx, report)
		var httpErr *agent.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("%s: client.Report error = %v, want *agent.HTTPError", tc.name, err)
		}
		if httpErr.StatusCode != 400 || httpErr.Code != protocol.CodeBadRequest {
			t.Fatalf("%s: HTTP error = %+v, want 400 %s", tc.name, httpErr, protocol.CodeBadRequest)
		}
		if httpErr.Message == "" {
			t.Fatalf("%s: empty error message", tc.name)
		}
	}

	reports, err := env.fixture.store.ListReports(ctx, cert.ID)
	if err != nil {
		t.Fatalf("ListReports after rejected reports: %v", err)
	}
	if len(reports) != 0 {
		t.Fatalf("rejected reports were persisted: %+v", reports)
	}

	valid.FingerprintSHA256 = " " + valid.FingerprintSHA256 + " "
	if err := client.Report(ctx, valid); err != nil {
		t.Fatalf("valid Report: %v", err)
	}
	reports, err = env.fixture.store.ListReports(ctx, cert.ID)
	if err != nil {
		t.Fatalf("ListReports after valid report: %v", err)
	}
	if len(reports) != 1 {
		t.Fatalf("reports = %+v, want 1", reports)
	}
	got := reports[0]
	if got.AgentID != enrolled.AgentID || got.Version != cert.CurrentVersion {
		t.Fatalf("stored report = %+v", got)
	}
	if got.FingerprintSHA256 != cert.FingerprintSHA256 {
		t.Fatalf("stored fingerprint = %q, want normalized %q", got.FingerprintSHA256, cert.FingerprintSHA256)
	}
	if !got.InstalledAt.Equal(now) {
		t.Fatalf("stored installed_at = %s, want %s", got.InstalledAt, now)
	}
}
