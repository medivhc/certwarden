package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/agent"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func TestAgentEnrollRejectsNonJSONContentType(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()

	created := createAgent(t, env.admin.URL, "content-type-node", []string{"example.com"})
	keys, err := agent.LoadOrCreateKeys(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateKeys: %v", err)
	}
	signingPEM, err := keys.SigningPublicPEM()
	if err != nil {
		t.Fatalf("SigningPublicPEM: %v", err)
	}
	encryptionKey, err := keys.EncryptionPublicKey()
	if err != nil {
		t.Fatalf("EncryptionPublicKey: %v", err)
	}
	body, err := json.Marshal(protocol.EnrollRequest{
		EnrollToken:         created.EnrollToken,
		Name:                "content-type-node",
		AgentVersion:        "test",
		SigningPublicKey:    signingPEM,
		EncryptionPublicKey: encryptionKey,
	})
	if err != nil {
		t.Fatalf("marshal enroll request: %v", err)
	}

	for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		req, err := http.NewRequest(http.MethodPost, env.api.URL+"/v1/agent/enroll", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("new enroll request: %v", err)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("enroll with Content-Type %q: %v", contentType, err)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("Content-Type %q: status = %d body=%s, want 400", contentType, resp.StatusCode, data)
		}
		if !strings.Contains(string(data), `"code":"bad_request"`) ||
			!strings.Contains(string(data), "Content-Type must be application/json") {
			t.Fatalf("Content-Type %q: body = %s, want bad_request content-type error", contentType, data)
		}
	}

	// Rejected requests must not burn the one-time enrollment token.
	req, err := http.NewRequest(http.MethodPost, env.api.URL+"/v1/agent/enroll", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new valid enroll request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("valid enroll: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("valid enroll status = %d body=%s, want 201", resp.StatusCode, data)
	}
}
