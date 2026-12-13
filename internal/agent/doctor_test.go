//go:build !windows

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/medivhc/certwarden/internal/config"
)

// TestDoctorRejectsGroupWritableOutputDir keeps the preflight from declaring a
// certificate directory safe when another local user could replace files in it.
// The directory itself may be readable by a web server (0755), but not
// writable by group/other.
func TestDoctorRejectsGroupWritableOutputDir(t *testing.T) {
	stateDir := t.TempDir()
	if err := os.Chmod(stateDir, 0o700); err != nil {
		t.Fatalf("chmod state_dir: %v", err)
	}
	outputDir := filepath.Join(t.TempDir(), "certs")
	if err := os.MkdirAll(outputDir, 0o700); err != nil {
		t.Fatalf("mkdir output_dir: %v", err)
	}
	if err := os.Chmod(outputDir, 0o0777); err != nil {
		t.Fatalf("chmod output_dir: %v", err)
	}
	cfg := config.AgentConfig{
		ServerURL:     "https://warden.example.com",
		AgentName:     "test-node",
		StateDir:      stateDir,
		OutputDir:     outputDir,
		CheckInterval: "6h",
		Jitter:        "10m",
		RenewBefore:   "720h",
		HTTPTimeout:   "30s",
		Files: config.FilesConfig{
			KeyMode:      "0600",
			CertMode:     "0644",
			KeepVersions: 2,
		},
	}
	err := NewDoctor(cfg).Check(context.Background())
	if err == nil {
		t.Fatal("doctor accepted a group/world-writable output_dir")
	}
	if !strings.Contains(err.Error(), "output_dir") || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("doctor error = %v, want an output_dir writability error", err)
	}
}
