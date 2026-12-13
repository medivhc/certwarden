package alerts

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Severity levels understood by the alert rules and notification channels.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

// Rule describes one expiry threshold. A certificate alerts when it has at most
// DaysBefore days left; the most urgent matching rule wins.
type Rule struct {
	Name       string `yaml:"name" json:"name"`
	DaysBefore int    `yaml:"days_before" json:"days_before"`
	Severity   string `yaml:"severity" json:"severity"`
}

// RuleFile is the on-disk YAML document accepted by LoadRulesFile.
type RuleFile struct {
	Rules []Rule `yaml:"rules" json:"rules"`
}

// DefaultRules returns the built-in expiry ladder used when no rules file or
// inline rules are configured. The values match the documented defaults.
func DefaultRules() []Rule {
	return []Rule{
		{Name: "expiring-30d", DaysBefore: 30, Severity: SeverityInfo},
		{Name: "expiring-14d", DaysBefore: 14, Severity: SeverityWarning},
		{Name: "expiring-7d", DaysBefore: 7, Severity: SeverityCritical},
		{Name: "expiring-1d", DaysBefore: 1, Severity: SeverityCritical},
	}
}

// ValidateRules checks a rule ladder for duplicate names, negative thresholds,
// and unknown severities. An empty list is invalid: callers should use
// DefaultRules instead.
func ValidateRules(rules []Rule) error {
	if len(rules) == 0 {
		return errors.New("alerts: at least one rule is required")
	}
	seen := make(map[string]struct{}, len(rules))
	thresholds := make(map[int]string, len(rules))
	for i, rule := range rules {
		name := strings.TrimSpace(rule.Name)
		if name == "" {
			return fmt.Errorf("alerts: rules[%d]: name is required", i)
		}
		if _, ok := seen[name]; ok {
			return fmt.Errorf("alerts: rule %q is duplicated", name)
		}
		seen[name] = struct{}{}
		if rule.DaysBefore < 0 {
			return fmt.Errorf("alerts: rule %s: days_before must not be negative", name)
		}
		if other, ok := thresholds[rule.DaysBefore]; ok {
			return fmt.Errorf("alerts: rules %q and %q share days_before %d", other, name, rule.DaysBefore)
		}
		thresholds[rule.DaysBefore] = name
		switch rule.Severity {
		case SeverityInfo, SeverityWarning, SeverityCritical:
		default:
			return fmt.Errorf("alerts: rule %s: severity %q must be info, warning, or critical", name, rule.Severity)
		}
	}
	return nil
}

// LoadRulesFile reads and validates a persisted alert rule ladder.
func LoadRulesFile(path string) ([]Rule, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("alerts: rules file path is required")
	}
	// #nosec G304 -- path is an operator-configured or server-managed location
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("alerts: read rules file: %w", err)
	}
	var doc RuleFile
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("alerts: parse rules file: %w", err)
	}
	if err := ValidateRules(doc.Rules); err != nil {
		return nil, fmt.Errorf("alerts: rules file %s: %w", path, err)
	}
	return doc.Rules, nil
}

// SaveRulesFile writes a validated rule ladder atomically with 0600
// permissions. It is used by tooling and tests; production normally ships a
// reviewed YAML file.
func SaveRulesFile(path string, rules []Rule) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("alerts: rules file path is required")
	}
	if err := ValidateRules(rules); err != nil {
		return err
	}
	raw, err := yaml.Marshal(RuleFile{Rules: rules})
	if err != nil {
		return fmt.Errorf("alerts: marshal rules: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("alerts: create rules directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".alert-rules-*")
	if err != nil {
		return fmt.Errorf("alerts: create rules temp file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("alerts: replace rules file: %w", err)
	}
	return nil
}

// MaxDaysBefore returns the largest threshold in the ladder. Schedulers use it
// to widen their expiry scan beyond the renewal window.
func MaxDaysBefore(rules []Rule) int {
	max := 0
	for _, rule := range rules {
		if rule.DaysBefore > max {
			max = rule.DaysBefore
		}
	}
	return max
}

// EvaluateExpiry selects the most urgent rule matching the certificate's
// remaining lifetime. daysLeft is rounded up so a certificate at 29d23h is
// still treated as 30 days for the first warning. It returns ok=false when no
// rule matches or the certificate has no expiry.
func EvaluateExpiry(notAfter, now time.Time, rules []Rule) (Rule, int, bool) {
	if notAfter.IsZero() {
		return Rule{}, 0, false
	}
	daysLeft := int(math.Ceil(notAfter.Sub(now).Hours() / 24))
	if daysLeft < 0 {
		// An active certificate that passed NotAfter is already expired. Report
		// it as zero days left instead of leaking a negative day count into
		// notification titles and payloads.
		daysLeft = 0
	}
	var best Rule
	found := false
	for _, rule := range rules {
		if daysLeft > rule.DaysBefore {
			continue
		}
		if !found || rule.DaysBefore < best.DaysBefore {
			best = rule
			found = true
		}
	}
	return best, daysLeft, found
}
