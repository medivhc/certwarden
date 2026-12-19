package tests

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// TestP57RFC2136ProviderContract locks the operator-facing surface of the
// RFC 2136 DNS-01 provider: the sample credentials file must stay valid, the
// config examples must keep the provider entry, and the docs must document
// the TSIG credential contract and zone restriction.
func TestP57RFC2136ProviderContract(t *testing.T) {
	var creds map[string]any
	if err := json.Unmarshal([]byte(readFile(t, "deploy/examples/rfc2136.json")), &creds); err != nil {
		t.Fatalf("deploy/examples/rfc2136.json is not valid JSON: %v", err)
	}
	for _, field := range []string{"nameserver", "tsig_key_name", "tsig_secret"} {
		value, _ := creds[field].(string)
		if strings.TrimSpace(value) == "" {
			t.Errorf("deploy/examples/rfc2136.json is missing %q", field)
		}
	}
	secret, _ := creds["tsig_secret"].(string)
	if decoded, err := base64.StdEncoding.DecodeString(secret); err != nil || len(decoded) == 0 {
		t.Errorf("deploy/examples/rfc2136.json tsig_secret is not non-empty base64")
	}

	for _, path := range []string{"deploy/examples/server.yaml", "docs/DEPLOY.md", "docs/DESIGN.md"} {
		doc := readFile(t, path)
		if !strings.Contains(doc, `type: "rfc2136"`) {
			t.Errorf("%s is missing the rfc2136 provider example", path)
		}
		if !strings.Contains(doc, "rfc2136.json") {
			t.Errorf("%s is missing the rfc2136 credentials path", path)
		}
	}

	deploy := readFile(t, "docs/DEPLOY.md")
	for _, want := range []string{
		"tsig_key_name",
		"tsig_secret",
		"tsig_algorithm",
		"hmac-sha256",
		"只允许在该 zone 内增删 TXT",
		"NOTAUTH",
	} {
		if !strings.Contains(deploy, want) {
			t.Errorf("docs/DEPLOY.md is missing %q", want)
		}
	}

	if strings.Contains(readFile(t, "cmd/warden-server/acme.go"), "not implemented yet") {
		t.Error("cmd/warden-server/acme.go still warns that rfc2136 is not implemented")
	}
	if !strings.Contains(readFile(t, "README.md"), "rfc2136") {
		t.Error("README.md does not list the rfc2136 DNS provider")
	}
}
