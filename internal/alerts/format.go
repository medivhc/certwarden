package alerts

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Webhook payload formats. JSON is the native certwarden schema and remains
// the default; the other presets adapt the same event to common receivers
// without a translation proxy.
const (
	FormatJSON      = "json"
	FormatSlack     = "slack"
	FormatDiscord   = "discord"
	FormatTeams     = "teams"
	FormatNtfy      = "ntfy"
	FormatPagerDuty = "pagerduty"
)

// Payload is the encoded body and transport metadata for one delivery.
type Payload struct {
	Body        []byte
	ContentType string
	Headers     map[string]string
}

// NormalizeFormat validates a webhook format name.
func NormalizeFormat(format string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", FormatJSON:
		return FormatJSON, nil
	case FormatSlack:
		return FormatSlack, nil
	case FormatDiscord:
		return FormatDiscord, nil
	case FormatTeams:
		return FormatTeams, nil
	case FormatNtfy:
		return FormatNtfy, nil
	case FormatPagerDuty:
		return FormatPagerDuty, nil
	default:
		return "", fmt.Errorf("alerts: webhook format %q must be json, slack, discord, teams, ntfy, or pagerduty", format)
	}
}

// FormatEvent encodes event for the given webhook format.
func FormatEvent(format string, event Event) (Payload, error) {
	format, err := NormalizeFormat(format)
	if err != nil {
		return Payload{}, err
	}
	switch format {
	case FormatSlack:
		body, err := json.Marshal(map[string]string{"text": formatText(event)})
		return jsonPayload(body, err)
	case FormatDiscord:
		body, err := json.Marshal(map[string]string{"content": clipRunes(formatText(event), 1900)})
		return jsonPayload(body, err)
	case FormatTeams:
		body, err := json.Marshal(map[string]any{
			"@type":      "MessageCard",
			"@context":   "https://schema.org/extensions",
			"summary":    event.Title,
			"title":      event.Title,
			"text":       formatText(event),
			"themeColor": mapSeverityColor(event.Severity),
		})
		return jsonPayload(body, err)
	case FormatNtfy:
		return Payload{
			Body:        []byte(formatText(event)),
			ContentType: "text/plain; charset=utf-8",
			Headers: map[string]string{
				"Title":    sanitizeHeader(event.Title),
				"Priority": mapNtfyPriority(event.Severity),
			},
		}, nil
	case FormatPagerDuty:
		return pagerDutyPayload(event)
	default:
		body, err := json.Marshal(event)
		return jsonPayload(body, err)
	}
}

func jsonPayload(body []byte, err error) (Payload, error) {
	if err != nil {
		return Payload{}, fmt.Errorf("alerts: marshal webhook payload: %w", err)
	}
	return Payload{Body: body, ContentType: "application/json"}, nil
}

func formatText(event Event) string {
	title := strings.TrimSpace(event.Title)
	message := strings.TrimSpace(event.Message)
	switch {
	case title == "" && message == "":
		return event.Type
	case title == "":
		return message
	case message == "":
		return title
	default:
		return title + "\n\n" + message
	}
}

func pagerDutyPayload(event Event) (Payload, error) {
	action := "trigger"
	severity := mapPagerDutySeverity(event.Severity)
	if isRecoveryType(event.Type) {
		action = "resolve"
		severity = "info"
	}
	body, err := json.Marshal(map[string]any{
		"event_action": action,
		"dedup_key":    "certwarden/" + event.CertificateID,
		"payload": map[string]any{
			"summary":  formatText(event),
			"source":   "certwarden",
			"severity": severity,
			"custom_details": map[string]any{
				"type":           event.Type,
				"certificate_id": event.CertificateID,
				"domain":         event.PrimaryDomain,
				"rule":           event.Rule,
				"days_left":      event.DaysLeft,
			},
		},
	})
	return jsonPayload(body, err)
}

func mapPagerDutySeverity(severity string) string {
	switch severityRank(severity) {
	case 3:
		return "critical"
	case 2:
		return "warning"
	default:
		return "info"
	}
}

func mapSeverityColor(severity string) string {
	switch severityRank(severity) {
	case 3:
		return "D93F0B"
	case 2:
		return "F2C744"
	default:
		return "2F81F7"
	}
}

func mapNtfyPriority(severity string) string {
	switch severityRank(severity) {
	case 3:
		return "urgent"
	case 2:
		return "high"
	case 1:
		return "low"
	default:
		return "default"
	}
}

func clipRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max-1]) + "…"
}
