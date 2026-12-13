package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// updateOpenAPISnapshot rewrites the checked-in contract snapshot. Use it only
// after reviewing the OpenAPI diff; the snapshot exists so an accidental edit to
// docs/openapi.yaml fails a test instead of silently changing the published
// contract.
var updateOpenAPISnapshot = flag.Bool("update", false,
	"rewrite internal/api/testdata/openapi.snapshot.json from docs/openapi.yaml")

const (
	openAPISnapshotPath = "testdata/openapi.snapshot.json"
	openAPISnapshotNote = "Generated from docs/openapi.yaml by TestOpenAPIContractSnapshot -update. Do not edit by hand."
)

// openAPISnapshot is the canonical, diffable form of the published OpenAPI
// document. The digest makes a changed contract obvious even when the JSON diff
// is large; the embedded document keeps the full operation/schema surface
// reviewable in one file.
type openAPISnapshot struct {
	Comment  string          `json:"comment"`
	SHA256   string          `json:"sha256"`
	Document json.RawMessage `json:"document"`
}

// TestOpenAPIContractSnapshot is the anti-drift gate for the whole OpenAPI
// document. Route and schema tests prove the document agrees with the Go types;
// this snapshot proves the document itself only changes intentionally.
func TestOpenAPIContractSnapshot(t *testing.T) {
	canonical := canonicalOpenAPIDocument(t)
	want, err := marshalOpenAPISnapshot(canonical)
	if err != nil {
		t.Fatalf("marshal OpenAPI snapshot: %v", err)
	}

	if *updateOpenAPISnapshot {
		if err := os.MkdirAll(filepath.Dir(openAPISnapshotPath), 0o755); err != nil {
			t.Fatalf("create snapshot directory: %v", err)
		}
		if err := os.WriteFile(openAPISnapshotPath, want, 0o644); err != nil {
			t.Fatalf("write %s: %v", openAPISnapshotPath, err)
		}
		t.Logf("updated %s (%s)", openAPISnapshotPath, snapshotDigest(canonical))
		return
	}

	got, err := os.ReadFile(openAPISnapshotPath)
	if err != nil {
		t.Fatalf("read %s: %v\nregenerate with: go test ./internal/api -run '^TestOpenAPIContractSnapshot$' -update", openAPISnapshotPath, err)
	}
	if bytes.Equal(got, want) {
		return
	}

	var previous openAPISnapshot
	_ = json.Unmarshal(got, &previous)
	t.Fatalf("docs/openapi.yaml no longer matches the contract snapshot %s\n"+
		"  snapshot sha256: %s\n"+
		"  current  sha256: %s\n"+
		"  first difference: %s\n"+
		"review the OpenAPI diff, then regenerate with:\n"+
		"  go test ./internal/api -run '^TestOpenAPIContractSnapshot$' -update",
		openAPISnapshotPath, previous.SHA256, snapshotDigest(canonical), firstDiff(got, want))
}

func canonicalOpenAPIDocument(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("read docs/openapi.yaml: %v", err)
	}
	var document any
	if err := yaml.Unmarshal(raw, &document); err != nil {
		t.Fatalf("parse docs/openapi.yaml: %v", err)
	}
	document = normalizeYAML(document)
	canonical, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatalf("canonicalize docs/openapi.yaml: %v", err)
	}
	return append(canonical, '\n')
}

// normalizeYAML makes the document safe for encoding/json. yaml.v3 normally
// returns string-keyed maps, but a non-string key or an implicit timestamp
// would otherwise make the snapshot non-deterministic or unencodable.
func normalizeYAML(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			typed[key] = normalizeYAML(item)
		}
		return typed
	case map[any]any:
		normalized := make(map[string]any, len(typed))
		for key, item := range typed {
			normalized[fmt.Sprint(key)] = normalizeYAML(item)
		}
		return normalized
	case []any:
		for i, item := range typed {
			typed[i] = normalizeYAML(item)
		}
		return typed
	case time.Time:
		return typed.UTC().Format(time.RFC3339Nano)
	default:
		return value
	}
}

func marshalOpenAPISnapshot(canonical []byte) ([]byte, error) {
	snapshot := openAPISnapshot{
		Comment:  openAPISnapshotNote,
		SHA256:   snapshotDigest(canonical),
		Document: canonical,
	}
	encoded, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func snapshotDigest(canonical []byte) string {
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

// firstDiff returns the first differing line with a small amount of context so
// a failed snapshot is actionable without opening the file first.
func firstDiff(want, got []byte) string {
	wantLines := strings.Split(string(want), "\n")
	gotLines := strings.Split(string(got), "\n")
	limit := len(wantLines)
	if len(gotLines) > limit {
		limit = len(gotLines)
	}
	for i := 0; i < limit; i++ {
		var wantLine, gotLine string
		if i < len(wantLines) {
			wantLine = wantLines[i]
		}
		if i < len(gotLines) {
			gotLine = gotLines[i]
		}
		if wantLine != gotLine {
			return fmt.Sprintf("line %d: snapshot %q, current %q", i+1, wantLine, gotLine)
		}
	}
	return "files differ only by trailing bytes"
}
