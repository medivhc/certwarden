package dns

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// loadEnvFile reads a simple KEY=VALUE credentials file. Blank lines and lines
// starting with # are ignored. Values may be quoted with single or double
// quotes; a leading "export " is accepted for compatibility with shell files.
func loadEnvFile(path string) (map[string]string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("dns: credentials_file is required")
	}
	// #nosec G304 -- path is an operator-configured or server-managed location
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("dns: read credentials file: %w", err)
	}
	return parseEnvValues(raw), nil
}

func parseEnvValues(raw []byte) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		if key != "" {
			out[key] = value
		}
	}
	return out
}

func loadEnvCredentials(cfg ProviderConfig) (map[string]string, error) {
	if cfg.Credentials != nil {
		return parseEnvValues(cfg.Credentials), nil
	}
	return loadEnvFile(cfg.CredentialsFile)
}

func loadJSONCredentials(cfg ProviderConfig, out any) error {
	if cfg.Credentials != nil {
		if err := json.Unmarshal(cfg.Credentials, out); err != nil {
			return fmt.Errorf("dns: parse inline credentials: %w", err)
		}
		return nil
	}
	return loadJSONFile(cfg.CredentialsFile, out)
}

func loadJSONFile(path string, out any) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("dns: credentials_file is required")
	}
	// #nosec G304 -- path is an operator-configured or server-managed location
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("dns: read credentials file: %w", err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("dns: parse credentials file: %w", err)
	}
	return nil
}

func providerTimeout(cfg ProviderConfig, fallback time.Duration) time.Duration {
	if cfg.Timeout > 0 {
		return cfg.Timeout
	}
	return fallback
}

// lookupTXT polls the system resolver until the wanted TXT value is visible or
// the context deadline expires. lego performs its own authoritative-NS check
// for issuance; this helper backs the provider-level contract and order
// continuation checks.
func lookupTXT(ctx context.Context, fqdn, want string) error {
	name := strings.TrimSuffix(strings.TrimSpace(fqdn), ".")
	if name == "" {
		return fmt.Errorf("dns: empty TXT name")
	}
	resolver := &netResolver{}
	return lookupTXTWith(ctx, resolver, name, want)
}

type txtResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

type netResolver struct{}

func (netResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, name)
}

func lookupTXTWith(ctx context.Context, resolver txtResolver, name, want string) error {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var last []string
	for {
		values, err := resolver.LookupTXT(ctx, name)
		if err == nil {
			last = values
			for _, value := range values {
				if strings.Trim(value, "\"") == want {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			if len(last) > 0 {
				return fmt.Errorf("dns: TXT %s has %v, want %q: %w", name, last, want, ctx.Err())
			}
			return fmt.Errorf("dns: TXT %s not visible: %w", name, ctx.Err())
		case <-ticker.C:
		}
	}
}
