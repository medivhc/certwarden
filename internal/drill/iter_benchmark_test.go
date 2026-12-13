package drill

import (
	"fmt"
	"testing"
)

// BenchmarkMultiCARotationConcurrent expands the p26 rotation storm along the
// CA-pool dimension: the certificate count and worker count stay fixed while
// the round-robin pool grows from 1 to 8 local CAs. It answers whether adding
// CAs actually raises rotation throughput once workers already overlap fsync
// waits, or whether the SQLite writer and shared disk remain the bottleneck.
func BenchmarkMultiCARotationConcurrent(b *testing.B) {
	const (
		certs   = 500
		workers = 32
	)
	for _, numCAs := range []int{1, 3, 5, 8} {
		b.Run(fmt.Sprintf("cas=%d/certs=%d/workers=%d", numCAs, certs, workers), func(b *testing.B) {
			benchmarkConcurrentRotation(b, certs, workers, numCAs)
		})
	}
}

// BenchmarkMultiCertRotationScale expands the concurrent rotation benchmark
// along the certificate-count dimension with a fixed 3-CA pool: 250/1000/2000
// certificates at 32 workers. The 2000-certificate case goes beyond the p26
// storm ceiling and exposes queueing and tail-latency growth on the shared
// SQLite writer.
func BenchmarkMultiCertRotationScale(b *testing.B) {
	const (
		numCAs  = 3
		workers = 32
	)
	for _, certs := range []int{250, 1000, 2000} {
		b.Run(fmt.Sprintf("certs=%d/cas=%d/workers=%d", certs, numCAs, workers), func(b *testing.B) {
			benchmarkConcurrentRotation(b, certs, workers, numCAs)
		})
	}
}

// BenchmarkMultiCertRotationTiers covers the production-representative
// 100/500/1000 certificate tiers at a fixed 3-CA pool and 32 workers. It
// complements BenchmarkMultiCertRotationScale (250/1000/2000) so the common
// small and medium batches can be compared without rerunning the 2000-cert
// tier, which amplifies fsync tail latency on a shared disk.
func BenchmarkMultiCertRotationTiers(b *testing.B) {
	const (
		numCAs  = 3
		workers = 32
	)
	for _, certs := range []int{100, 500, 1000} {
		b.Run(fmt.Sprintf("certs=%d/cas=%d/workers=%d", certs, numCAs, workers), func(b *testing.B) {
			benchmarkConcurrentRotation(b, certs, workers, numCAs)
		})
	}
}
