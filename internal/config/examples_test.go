package config

import (
	"path/filepath"
	"testing"
)

// TestExampleAgentConfigLoads keeps deploy/examples/agent.yaml compatible with
// the strict loader used by `warden-agent`. The server example has an
// equivalent guard in acme_failover_test.go.
func TestExampleAgentConfigLoads(t *testing.T) {
	path := filepath.Join("..", "..", "deploy", "examples", "agent.yaml")
	cfg, err := LoadAgent(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	if cfg.ServerURL == "" {
		t.Fatal("example agent.yaml has no server_url")
	}
}
