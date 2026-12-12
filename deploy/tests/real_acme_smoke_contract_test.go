// Package tests keeps the real-ACME staging smoke page discoverable and
// aligned with the rest of the release documentation.
package tests

import (
	"strings"
	"testing"
)

const realACMESmokeDoc = "docs/REAL-ACME-SMOKE.md"

func TestRealACMESmokeDocIsCompleteAndLinked(t *testing.T) {
	doc := readFile(t, realACMESmokeDoc)
	for _, want := range []string{
		"真实 ACME 冒烟验收",
		"HTTP-01",
		"DNS-01",
		"Let's Encrypt staging",
		"order_id",
		"warden-server verify",
		"失败排查表",
		"通过标准",
		"清理",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s is missing %q", realACMESmokeDoc, want)
		}
	}

	links := map[string]string{
		"README.md":            "docs/REAL-ACME-SMOKE.md",
		"docs/QUICKSTART.md":   "REAL-ACME-SMOKE.md",
		"docs/FAQ.md":          "REAL-ACME-SMOKE.md",
		"docs/CLI.md":          "REAL-ACME-SMOKE.md",
		"docs/DEPLOY.md":       "REAL-ACME-SMOKE.md",
		"RELEASE-CHECKLIST.md": "docs/REAL-ACME-SMOKE.md",
	}
	for file, target := range links {
		if !strings.Contains(readFile(t, file), target) {
			t.Errorf("%s does not link to %s", file, target)
		}
	}
}
