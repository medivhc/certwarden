package dns

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// execCredentials is the JSON document accepted by the exec provider.
//
//	{
//	  "present": ["/usr/local/bin/acme-dns", "present"],
//	  "cleanup": ["/usr/local/bin/acme-dns", "cleanup"],
//	  "timeout": "30s"
//	}
//
// The record name and value are appended as the final two arguments and are
// also exported as CERTWARDEN_DNS_FQDN / CERTWARDEN_DNS_VALUE. Commands are
// executed directly, never through a shell.
type execCredentials struct {
	Present []string `json:"present"`
	Cleanup []string `json:"cleanup"`
	Timeout string   `json:"timeout"`
}

type execProvider struct {
	present []string
	cleanup []string
	timeout time.Duration
}

func newExec(cfg ProviderConfig) (DNSProvider, error) {
	var creds execCredentials
	if err := loadJSONFile(cfg.CredentialsFile, &creds); err != nil {
		return nil, err
	}
	if len(creds.Present) == 0 {
		return nil, fmt.Errorf("dns: exec provider %q: present command is required", cfg.Name)
	}
	if len(creds.Cleanup) == 0 {
		return nil, fmt.Errorf("dns: exec provider %q: cleanup command is required", cfg.Name)
	}
	timeout := providerTimeout(cfg, 30*time.Second)
	if creds.Timeout != "" {
		parsed, err := time.ParseDuration(creds.Timeout)
		if err != nil {
			return nil, fmt.Errorf("dns: exec provider %q: timeout: %w", cfg.Name, err)
		}
		timeout = parsed
	}
	return &execProvider{present: creds.Present, cleanup: creds.Cleanup, timeout: timeout}, nil
}

func (p *execProvider) Present(ctx context.Context, fqdn, value string) error {
	return p.run(ctx, "present", p.present, fqdn, value)
}

func (p *execProvider) CleanUp(ctx context.Context, fqdn, value string) error {
	return p.run(context.WithoutCancel(ctx), "cleanup", p.cleanup, fqdn, value)
}

func (p *execProvider) CheckPropagation(ctx context.Context, fqdn, value string) error {
	return lookupTXT(ctx, fqdn, value)
}

func (p *execProvider) run(ctx context.Context, action string, command []string, fqdn, value string) error {
	if len(command) == 0 {
		return fmt.Errorf("dns: exec %s command is not configured", action)
	}
	runCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	args := append(append([]string(nil), command[1:]...), fqdn, value)
	cmd := exec.CommandContext(runCtx, command[0], args...)
	cmd.Env = append(os.Environ(),
		"CERTWARDEN_DNS_ACTION="+action,
		"CERTWARDEN_DNS_FQDN="+fqdn,
		"CERTWARDEN_DNS_VALUE="+value,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("dns: exec %s %s: %w: %s", action, strings.Join(command, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}

// execCredentialsDoc is exported for tests that need to render a credentials
// file without duplicating the wire format.
func execCredentialsDoc(present, cleanup []string, timeout time.Duration) ([]byte, error) {
	doc := execCredentials{Present: present, Cleanup: cleanup}
	if timeout > 0 {
		doc.Timeout = timeout.String()
	}
	return json.MarshalIndent(doc, "", "  ")
}
