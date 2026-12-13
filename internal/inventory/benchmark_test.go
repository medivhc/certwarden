package inventory

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/dashboard"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/telemetry"
)

// BenchmarkAgentLifecycleProjection measures the periodic serve path that
// projects registered agents and their newest report into the lifecycle gauges.
// Certificates are intentionally empty so the number reflects agent-series
// cost, including label construction and whole-family replacement.
func BenchmarkAgentLifecycleProjection(b *testing.B) {
	for _, size := range []int{100, 1_000, 10_000} {
		b.Run(fmt.Sprintf("agents=%d", size), func(b *testing.B) {
			now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
			agents := make([]*model.Agent, 0, size)
			reports := make([]*model.AgentReport, 0, size)
			reportSeen := now.Add(-time.Minute)
			for i := 0; i < size; i++ {
				lastSeen := now.Add(-time.Duration(i%30) * time.Minute)
				agent := &model.Agent{
					ID:         fmt.Sprintf("agt_%06d", i),
					Name:       fmt.Sprintf("edge-%06d", i),
					Status:     model.AgentActive,
					Version:    "v1.0.0",
					CreatedAt:  now.Add(-24 * time.Hour),
					LastSeenAt: &lastSeen,
				}
				agents = append(agents, agent)
				reports = append(reports, &model.AgentReport{
					AgentID:           agent.ID,
					CertificateID:     "cert_bench",
					Version:           1,
					FingerprintSHA256: "bench",
					InstalledAt:       reportSeen,
					LastSeenAt:        reportSeen,
				})
			}
			source := &fakeSource{
				statusCounts: map[string]int{},
				agents:       agents,
				reports:      reports,
			}
			metrics := telemetry.NewMetrics()
			ctx := context.Background()

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				summary, err := Refresh(ctx, source, metrics, now, dashboard.Thresholds{})
				if err != nil {
					b.Fatalf("Refresh: %v", err)
				}
				if summary.AgentSeries != size {
					b.Fatalf("agent series = %d, want %d", summary.AgentSeries, size)
				}
			}
			b.StopTimer()
			if got := metrics.Render(); got == "" {
				b.Fatal("metrics render is empty")
			}
		})
	}
}
