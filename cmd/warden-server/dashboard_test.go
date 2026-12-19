package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/dashboard"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func TestDashboardCLIRedactDomainsFlag(t *testing.T) {
	now := time.Now().UTC()
	dir := seedCheckDB(t, now, []checkSeedCertificate{
		{id: "cert_redact", domain: "secret.example.com", notAfter: now.Add(100 * 24 * time.Hour)},
	}, nil, nil)

	ui, out, errOut := newTestUI()
	if err := runDashboardUI(ui, []string{"--data-dir", dir, "--json", "--redact-domains"}); err != nil {
		t.Fatalf("dashboard --json --redact-domains: %v\n%s", err, errOut.String())
	}
	if strings.Contains(out.String(), "secret.example.com") {
		t.Fatalf("redacted JSON leaked plaintext domain:\n%s", out.String())
	}
	var snapshot protocol.Snapshot
	if err := json.Unmarshal(out.Bytes(), &snapshot); err != nil {
		t.Fatalf("decode snapshot: %v\n%s", err, out.String())
	}
	if len(snapshot.Certificates) != 1 {
		t.Fatalf("certificates = %d, want 1", len(snapshot.Certificates))
	}
	want := dashboard.RedactDomain("secret.example.com")
	if got := snapshot.Certificates[0].PrimaryDomain; got != want {
		t.Fatalf("primary_domain = %q, want %q", got, want)
	}
	if got := snapshot.Certificates[0].Names; len(got) != 1 || got[0] != want {
		t.Fatalf("names = %v, want [%q]", got, want)
	}

	// Without the flag the CLI keeps the historical plaintext snapshot.
	ui, out, _ = newTestUI()
	if err := runDashboardUI(ui, []string{"--data-dir", dir, "--json"}); err != nil {
		t.Fatalf("dashboard --json: %v", err)
	}
	if !strings.Contains(out.String(), "secret.example.com") {
		t.Fatalf("default JSON lost plaintext domain:\n%s", out.String())
	}
}
