package monitoring

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type prometheusConfig struct {
	RuleFiles []string `yaml:"rule_files"`
	Alerting  struct {
		Alertmanagers []struct {
			StaticConfigs []struct {
				Targets []string `yaml:"targets"`
			} `yaml:"static_configs"`
		} `yaml:"alertmanagers"`
	} `yaml:"alerting"`
	ScrapeConfigs []struct {
		JobName       string `yaml:"job_name"`
		MetricsPath   string `yaml:"metrics_path"`
		StaticConfigs []struct {
			Targets []string          `yaml:"targets"`
			Labels  map[string]string `yaml:"labels"`
		} `yaml:"static_configs"`
	} `yaml:"scrape_configs"`
}

type alertmanagerConfig struct {
	Route struct {
		Receiver string    `yaml:"receiver"`
		GroupBy  []string  `yaml:"group_by"`
		Routes   []amRoute `yaml:"routes"`
	} `yaml:"route"`
	InhibitRules []struct {
		SourceMatchers []string `yaml:"source_matchers"`
		TargetMatchers []string `yaml:"target_matchers"`
		Equal          []string `yaml:"equal"`
	} `yaml:"inhibit_rules"`
	Receivers []struct {
		Name           string `yaml:"name"`
		WebhookConfigs []struct {
			URL          string `yaml:"url"`
			SendResolved bool   `yaml:"send_resolved"`
		} `yaml:"webhook_configs"`
	} `yaml:"receivers"`
}

type amRoute struct {
	Matchers       []string  `yaml:"matchers"`
	Receiver       string    `yaml:"receiver"`
	RepeatInterval string    `yaml:"repeat_interval"`
	Routes         []amRoute `yaml:"routes"`
}

func readYAML(t *testing.T, path string, out any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := yaml.Unmarshal(data, out); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
}

func TestPrometheusConfigScrapesCertwarden(t *testing.T) {
	var cfg prometheusConfig
	readYAML(t, "prometheus.yml", &cfg)

	foundRules := false
	for _, path := range cfg.RuleFiles {
		if strings.Contains(path, "certwarden.rules.yaml") {
			foundRules = true
		}
	}
	if !foundRules {
		t.Fatalf("rule_files = %v, want certwarden.rules.yaml", cfg.RuleFiles)
	}
	if len(cfg.Alerting.Alertmanagers) == 0 {
		t.Fatal("no alertmanager configured")
	}
	var targets []string
	for _, am := range cfg.Alerting.Alertmanagers {
		for _, sc := range am.StaticConfigs {
			targets = append(targets, sc.Targets...)
		}
	}
	if !contains(targets, "alertmanager:9093") {
		t.Fatalf("alertmanager targets = %v", targets)
	}

	var certwarden, readyz bool
	for _, job := range cfg.ScrapeConfigs {
		for _, sc := range job.StaticConfigs {
			if job.JobName == "certwarden" {
				if job.MetricsPath != "/metrics" {
					t.Errorf("certwarden metrics_path = %q, want /metrics", job.MetricsPath)
				}
				if sc.Labels["service"] != "certwarden" {
					t.Errorf("certwarden labels = %v, want service=certwarden", sc.Labels)
				}
				if len(sc.Targets) == 0 || !strings.Contains(sc.Targets[0], ":8443") {
					t.Errorf("certwarden targets = %v", sc.Targets)
				}
				certwarden = true
			}
			if job.JobName == "certwarden-readyz" {
				if len(sc.Targets) == 0 || !strings.Contains(sc.Targets[0], "/readyz") {
					t.Errorf("readyz targets = %v", sc.Targets)
				}
				readyz = true
			}
		}
	}
	if !certwarden {
		t.Fatal("no certwarden scrape job")
	}
	if !readyz {
		t.Fatal("no certwarden-readyz probe job")
	}
}

func TestAlertmanagerRoutesTiersToReceivers(t *testing.T) {
	var cfg alertmanagerConfig
	readYAML(t, "alertmanager.yml", &cfg)

	if cfg.Route.Receiver == "" {
		t.Fatal("route.receiver is empty")
	}
	receivers := map[string]bool{}
	for _, r := range cfg.Receivers {
		receivers[r.Name] = true
		if len(r.WebhookConfigs) == 0 {
			t.Errorf("receiver %q has no webhook_configs", r.Name)
		}
		for _, wh := range r.WebhookConfigs {
			if !strings.Contains(wh.URL, "receiver:19090") {
				t.Errorf("receiver %q URL = %q", r.Name, wh.URL)
			}
			if !wh.SendResolved {
				t.Errorf("receiver %q does not send resolved notifications", r.Name)
			}
		}
	}
	if !receivers[cfg.Route.Receiver] {
		t.Fatalf("root receiver %q is not defined", cfg.Route.Receiver)
	}

	want := map[string]string{
		`tier="L3"`: "1h",
		`tier="L2"`: "4h",
		`tier="L1"`: "12h",
	}
	seen := map[string]bool{}
	for _, route := range cfg.Route.Routes {
		for _, matcher := range route.Matchers {
			for wantMatcher, interval := range want {
				if matcher != wantMatcher {
					continue
				}
				seen[wantMatcher] = true
				if route.Receiver == "" || !receivers[route.Receiver] {
					t.Errorf("route %s receiver %q is not defined", matcher, route.Receiver)
				}
				if route.RepeatInterval != interval {
					t.Errorf("route %s repeat_interval = %q, want %q", matcher, route.RepeatInterval, interval)
				}
				if !strings.Contains(route.Receiver, map[string]string{
					`tier="L3"`: "oncall",
					`tier="L2"`: "chat",
					`tier="L1"`: "chat",
				}[matcher]) {
					t.Errorf("route %s receiver = %q", matcher, route.Receiver)
				}
			}
		}
	}
	for matcher := range want {
		if !seen[matcher] {
			t.Errorf("no route for %s", matcher)
		}
	}
	if len(cfg.InhibitRules) < 2 {
		t.Fatalf("inhibit_rules = %d, want L3>L2>L1 suppression", len(cfg.InhibitRules))
	}
}

func TestComposeWiresConfigsAndReceiver(t *testing.T) {
	var cfg struct {
		Services map[string]struct {
			Image   string   `yaml:"image"`
			Volumes []string `yaml:"volumes"`
			Build   struct {
				Context    string `yaml:"context"`
				Dockerfile string `yaml:"dockerfile"`
			} `yaml:"build"`
		} `yaml:"services"`
	}
	readYAML(t, "compose.yaml", &cfg)

	for _, name := range []string{"prometheus", "alertmanager", "receiver", "blackbox-exporter"} {
		if _, ok := cfg.Services[name]; !ok {
			t.Fatalf("compose is missing service %q", name)
		}
	}
	if svc := cfg.Services["prometheus"]; svc.Image == "" || !hasVolume(svc.Volumes, "prometheus.yml") {
		t.Fatalf("prometheus service = %+v", svc)
	}
	if svc := cfg.Services["alertmanager"]; svc.Image == "" || !hasVolume(svc.Volumes, "alertmanager.yml") {
		t.Fatalf("alertmanager service = %+v", svc)
	}
	if svc := cfg.Services["receiver"]; svc.Build.Dockerfile == "" {
		t.Fatalf("receiver service has no build context: %+v", svc)
	}
	if !hasVolume(cfg.Services["prometheus"].Volumes, "certwarden.rules.yaml") {
		t.Fatal("prometheus does not mount certwarden.rules.yaml")
	}
}

func TestReceiverDockerfileExists(t *testing.T) {
	if _, err := os.Stat("receiver/Dockerfile"); err != nil {
		t.Fatalf("receiver/Dockerfile: %v", err)
	}
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func hasVolume(volumes []string, substr string) bool {
	for _, v := range volumes {
		if strings.Contains(v, substr) {
			return true
		}
	}
	return false
}
