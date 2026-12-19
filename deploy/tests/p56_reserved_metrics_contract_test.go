package tests

import (
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/telemetry"
)

// TestP56ReservedMetricsFullyWired locks the p56 milestone: the catalog has no
// reserved families left, the distribution and DNS-01 call sites exist in
// production code, and the operator docs no longer present them as pending.
func TestP56ReservedMetricsFullyWired(t *testing.T) {
	for _, family := range telemetry.Catalog() {
		if !family.Wired {
			t.Errorf("catalog family %s is still reserved", family.Name)
		}
	}

	source := readProductionGo(t)
	for _, call := range []string{
		"DistributionMiddleware(",
		"ObserveDNS(",
	} {
		if !strings.Contains(source, call) {
			t.Errorf("production code is missing %q", call)
		}
	}

	docs := readFile(t, "docs/TELEMETRY.md")
	if strings.Contains(docs, "⏳ 预留") {
		t.Error("docs/TELEMETRY.md still advertises reserved metrics")
	}
	for _, want := range []string{
		"DistributionMiddleware",
		"dnsPresentMetrics",
		"CertwardenDistributionErrors",
		"CertwardenDNSFailures",
	} {
		if !strings.Contains(docs, want) {
			t.Errorf("docs/TELEMETRY.md is missing %q", want)
		}
	}

	prometheus := readFile(t, "deploy/prometheus/README.md")
	if strings.Contains(prometheus, "待 DNS 接线") || strings.Contains(prometheus, "待分发 API 接线") {
		t.Error("deploy/prometheus/README.md still marks distribution/DNS metrics as pending")
	}
}
