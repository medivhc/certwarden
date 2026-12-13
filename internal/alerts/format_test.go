package alerts

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func sampleFormatEvent() Event {
	days := 7
	notAfter := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	return Event{
		Schema:        Schema,
		Type:          EventExpiryWarning,
		SentAt:        time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
		Severity:      SeverityWarning,
		Title:         "certificate expiring in 7 days: example.com",
		Message:       "certificate example.com has 7 day(s) left",
		CertificateID: "cert_1",
		PrimaryDomain: "example.com",
		Rule:          "7d",
		DaysLeft:      &days,
		NotAfter:      &notAfter,
	}
}

func TestFormatEventPresets(t *testing.T) {
	event := sampleFormatEvent()
	for _, format := range []string{FormatJSON, FormatSlack, FormatDiscord, FormatTeams, FormatNtfy, FormatPagerDuty} {
		t.Run(format, func(t *testing.T) {
			payload, err := FormatEvent(format, event)
			if err != nil {
				t.Fatalf("FormatEvent: %v", err)
			}
			if len(payload.Body) == 0 {
				t.Fatal("empty payload body")
			}
			if format == FormatJSON {
				if payload.ContentType != "application/json" {
					t.Fatalf("content type = %q", payload.ContentType)
				}
				var decoded Event
				if err := json.Unmarshal(payload.Body, &decoded); err != nil {
					t.Fatalf("decode json payload: %v", err)
				}
				if decoded.CertificateID != "cert_1" || decoded.DaysLeft == nil || *decoded.DaysLeft != 7 {
					t.Fatalf("decoded event = %+v", decoded)
				}
			}
			if format == FormatNtfy {
				if payload.ContentType != "text/plain; charset=utf-8" {
					t.Fatalf("ntfy content type = %q", payload.ContentType)
				}
				if payload.Headers["Priority"] != "high" {
					t.Fatalf("ntfy priority = %q", payload.Headers["Priority"])
				}
				if !strings.Contains(string(payload.Body), "example.com") {
					t.Fatalf("ntfy body = %s", payload.Body)
				}
			}
		})
	}
}

func TestFormatEventSlackDiscordAndTeamsShapes(t *testing.T) {
	event := sampleFormatEvent()
	slack, err := FormatEvent(FormatSlack, event)
	if err != nil {
		t.Fatalf("slack: %v", err)
	}
	var slackBody map[string]string
	if err := json.Unmarshal(slack.Body, &slackBody); err != nil {
		t.Fatalf("decode slack: %v", err)
	}
	if !strings.Contains(slackBody["text"], event.Title) {
		t.Fatalf("slack text = %q", slackBody["text"])
	}
	discord, err := FormatEvent(FormatDiscord, event)
	if err != nil {
		t.Fatalf("discord: %v", err)
	}
	var discordBody map[string]string
	if err := json.Unmarshal(discord.Body, &discordBody); err != nil {
		t.Fatalf("decode discord: %v", err)
	}
	if !strings.Contains(discordBody["content"], event.Title) {
		t.Fatalf("discord content = %q", discordBody["content"])
	}
	teams, err := FormatEvent(FormatTeams, event)
	if err != nil {
		t.Fatalf("teams: %v", err)
	}
	var teamsBody map[string]any
	if err := json.Unmarshal(teams.Body, &teamsBody); err != nil {
		t.Fatalf("decode teams: %v", err)
	}
	if teamsBody["title"] != event.Title || teamsBody["themeColor"] == "" {
		t.Fatalf("teams body = %+v", teamsBody)
	}
}

func TestFormatEventPagerDutyRecoveryResolves(t *testing.T) {
	event := sampleFormatEvent()
	trigger, err := FormatEvent(FormatPagerDuty, event)
	if err != nil {
		t.Fatalf("pagerduty: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(trigger.Body, &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["event_action"] != "trigger" {
		t.Fatalf("action = %v", body["event_action"])
	}
	event.Type = EventExpiryRecovered
	resolve, err := FormatEvent(FormatPagerDuty, event)
	if err != nil {
		t.Fatalf("pagerduty recovery: %v", err)
	}
	if err := json.Unmarshal(resolve.Body, &body); err != nil {
		t.Fatalf("decode recovery: %v", err)
	}
	if body["event_action"] != "resolve" {
		t.Fatalf("recovery action = %v", body["event_action"])
	}
}

func TestNormalizeFormatValidation(t *testing.T) {
	for _, input := range []string{"", "JSON", " Slack ", "discord", "teams", "ntfy", "pagerduty"} {
		if _, err := NormalizeFormat(input); err != nil {
			t.Fatalf("NormalizeFormat(%q): %v", input, err)
		}
	}
	if _, err := NormalizeFormat("telegram"); err == nil {
		t.Fatal("NormalizeFormat accepted an unknown format")
	}
}

func TestParseTemplatesAndApply(t *testing.T) {
	templates, err := ParseTemplates(
		"[{{.Severity}}] {{.PrimaryDomain}} {{.DaysLeft}}d",
		"rule={{.Rule}} not_after={{.NotAfter}} type={{.Type}}\n{{.Message}}",
	)
	if err != nil {
		t.Fatalf("ParseTemplates: %v", err)
	}
	event, err := templates.Apply(sampleFormatEvent())
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if event.Title != "[warning] example.com 7d" {
		t.Fatalf("title = %q", event.Title)
	}
	want := "rule=7d not_after=2027-01-01T00:00:00Z type=certificate.expiring\ncertificate example.com has 7 day(s) left"
	if event.Message != want {
		t.Fatalf("message = %q, want %q", event.Message, want)
	}
	if templates, err := ParseTemplates("", ""); err != nil || templates != nil {
		t.Fatalf("empty templates = %v, %v", templates, err)
	}
	if _, err := ParseTemplates("{{.Broken", ""); err == nil {
		t.Fatal("ParseTemplates accepted a broken template")
	}
}

func TestTemplatesRejectOversizedOutput(t *testing.T) {
	templates, err := ParseTemplates("", strings.Repeat("x", 17<<10))
	if err != nil {
		t.Fatalf("ParseTemplates: %v", err)
	}
	if _, err := templates.Apply(sampleFormatEvent()); err == nil {
		t.Fatal("Apply accepted a template larger than the output budget")
	}
}
