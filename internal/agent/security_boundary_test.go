package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/pkg/protocol"
)

// TestValidateRejectsUnsafeBundlePathFields covers the certificate ID and
// version that are joined into the output directory. A hostile or buggy server
// must not be able to steer the agent outside its output root.
func TestValidateRejectsUnsafeBundlePathFields(t *testing.T) {
	installer := NewInstaller(config.AgentConfig{})
	cases := map[string]*protocol.Bundle{
		"parent escape": {CertificateID: "../escape", Version: 1},
		"absolute path": {CertificateID: "/etc/passwd", Version: 1},
		"nested path":   {CertificateID: "cert_x/../../y", Version: 1},
		"windows path":  {CertificateID: `cert_x\..\y`, Version: 1},
		"empty id":      {CertificateID: "", Version: 1},
		"zero version":  {CertificateID: "cert_0123456789abcdef", Version: 0},
		"negative ver":  {CertificateID: "cert_0123456789abcdef", Version: -1},
	}
	for name, bundle := range cases {
		t.Run(name, func(t *testing.T) {
			bundle.Schema = protocol.BundleSchema
			bundle.SealedKeyAlg = protocol.SealedKeyAlg
			_, err := installer.Validate(context.Background(), bundle)
			if err == nil {
				t.Fatal("Validate accepted a bundle with unsafe path fields")
			}
			if !strings.Contains(err.Error(), "unsafe certificate id") &&
				!strings.Contains(err.Error(), "invalid bundle version") {
				t.Fatalf("error = %v, want an unsafe id or version rejection", err)
			}
		})
	}
}
