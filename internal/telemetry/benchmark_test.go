package telemetry

import (
	"fmt"
	"testing"
	"time"
)

// BenchmarkAgentLifecycleExposition measures scrape-time work for the agent
// lifecycle families: replace the whole last-seen series, then render the
// Prometheus text exposition. It is the cost Prometheus pays every scrape.
func BenchmarkAgentLifecycleExposition(b *testing.B) {
	for _, size := range []int{100, 1_000, 10_000} {
		b.Run(fmt.Sprintf("agents=%d", size), func(b *testing.B) {
			series := make(map[string]time.Time, size)
			base := time.Unix(1_700_000_000, 0)
			for i := 0; i < size; i++ {
				series[fmt.Sprintf("edge-%06d", i)] = base.Add(time.Duration(i) * time.Second)
			}
			metrics := NewMetrics()
			metrics.SetAgentTotal("active", size)

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				metrics.SetAgentLastSeenSeries(series)
				if out := metrics.Render(); out == "" {
					b.Fatal("empty exposition")
				}
			}
		})
	}
}
