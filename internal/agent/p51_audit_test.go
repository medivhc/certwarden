package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/pkg/protocol"
)

func auditAgentConfig(t *testing.T) config.AgentConfig {
	t.Helper()
	return config.AgentConfig{OutputDir: t.TempDir()}
}

func TestSafeCertificateID(t *testing.T) {
	valid := []string{
		"cert_0123456789abcdef0123",
		"cert_abc",
		"A1",
		strings.Repeat("a", 128),
	}
	for _, id := range valid {
		if !safeCertificateID(id) {
			t.Errorf("safeCertificateID(%q) = false, want true", id)
		}
	}
	invalid := []string{
		"",
		".hidden",
		"trailing.",
		"../escape",
		"a/b",
		`a\b`,
		"a b",
		"a\x00b",
		"a..b",
		"C:evil",
		"-leading",
		"_leading",
		"trailing_",
		strings.Repeat("a", 129),
	}
	for _, id := range invalid {
		if safeCertificateID(id) {
			t.Errorf("safeCertificateID(%q) = true, want false", id)
		}
	}
}

func TestInstallerValidateRejectsUnsafeCertificateID(t *testing.T) {
	installer := NewInstaller(auditAgentConfig(t))
	for _, id := range []string{"../escape", "a/b", `a\b`, "a\x00b", strings.Repeat("a", 129)} {
		b := &protocol.Bundle{
			Schema:        protocol.BundleSchema,
			SealedKeyAlg:  protocol.SealedKeyAlg,
			CertificateID: id,
			Version:       1,
		}
		if _, err := installer.Validate(context.Background(), b); err == nil || !strings.Contains(err.Error(), "unsafe certificate id") {
			t.Fatalf("Validate(%q) error = %v, want unsafe certificate id", id, err)
		}
	}
}

func TestInstallerValidateRejectsUnsafeBundleNames(t *testing.T) {
	installer := NewInstaller(auditAgentConfig(t))
	b := &protocol.Bundle{
		Schema:        protocol.BundleSchema,
		SealedKeyAlg:  protocol.SealedKeyAlg,
		CertificateID: "cert_0123456789abcdef",
		Version:       1,
		Names:         []string{"exa mple.com"},
	}
	if _, err := installer.Validate(context.Background(), b); err == nil || !strings.Contains(err.Error(), "bundle names") {
		t.Fatalf("Validate error = %v, want bundle names error", err)
	}
}
