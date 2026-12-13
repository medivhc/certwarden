package tests

import (
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestContractAuditCoversEveryOpenAPIOperation keeps docs/contract-audit.md from
// going stale. The report is the W-42 deliverable, so every published operation
// must appear as a table row and every component schema must be named.
func TestContractAuditCoversEveryOpenAPIOperation(t *testing.T) {
	var doc struct {
		Paths      map[string]map[string]any `yaml:"paths"`
		Components struct {
			Schemas map[string]any `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, "docs/openapi.yaml")), &doc); err != nil {
		t.Fatalf("parse docs/openapi.yaml: %v", err)
	}
	report := readFile(t, "docs/contract-audit.md")

	methods := map[string]bool{
		"get": true, "post": true, "put": true, "patch": true,
		"delete": true, "head": true, "options": true,
	}
	operations := 0
	for path, entries := range doc.Paths {
		for method := range entries {
			if !methods[strings.ToLower(method)] {
				continue
			}
			operations++
			row := fmt.Sprintf("| %s | `%s` |", strings.ToUpper(method), path)
			if !strings.Contains(report, row) {
				t.Errorf("docs/contract-audit.md is missing endpoint row %q", row)
			}
		}
	}
	if operations == 0 {
		t.Fatal("docs/openapi.yaml has no operations")
	}
	if want := fmt.Sprintf("%d 个操作", operations); !strings.Contains(report, want) {
		t.Errorf("docs/contract-audit.md does not state %q", want)
	}
	if want := fmt.Sprintf("%d 个 schema", len(doc.Components.Schemas)); !strings.Contains(report, want) {
		t.Errorf("docs/contract-audit.md does not state %q", want)
	}
	for name := range doc.Components.Schemas {
		if !strings.Contains(report, "`"+name+"`") {
			t.Errorf("docs/contract-audit.md does not mention schema %q", name)
		}
	}
	for i := 1; i <= 8; i++ {
		if want := fmt.Sprintf("D%d（已修复）", i); !strings.Contains(report, want) {
			t.Errorf("docs/contract-audit.md is missing finding %q", want)
		}
	}
}
