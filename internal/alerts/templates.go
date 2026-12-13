package alerts

import (
	"bytes"
	"fmt"
	"text/template"
	"time"
)

// Templates renders the operator-facing title and message from an Event.
//
// The template data exposes the payload fields as plain values plus an Event
// field for the full record:
//
//	{{.Type}} {{.Severity}} {{.CertificateID}} {{.PrimaryDomain}} {{.Rule}}
//	{{.DaysLeft}} {{.NotAfter}} {{.RenewalID}} {{.Trigger}} {{.Error}}
//	{{.Title}} {{.Message}} {{.SentAt}}
//	{{.Event.NotAfter}} (raw pointer field)
//
// NotAfter and SentAt are formatted as RFC3339 strings, and DaysLeft is an int
// (zero when the payload does not carry it).
type Templates struct {
	title   *template.Template
	message *template.Template
}

// templateData is the value passed to text/template. It deliberately avoids
// *int/*time.Time fields so templates print values rather than addresses.
type templateData struct {
	Event         Event
	Type          string
	Severity      string
	Title         string
	Message       string
	CertificateID string
	PrimaryDomain string
	Rule          string
	RenewalID     string
	Trigger       string
	Error         string
	DaysLeft      int
	NotAfter      string
	SentAt        string
}

func newTemplateData(event Event) templateData {
	data := templateData{
		Event:         event,
		Type:          event.Type,
		Severity:      event.Severity,
		Title:         event.Title,
		Message:       event.Message,
		CertificateID: event.CertificateID,
		PrimaryDomain: event.PrimaryDomain,
		Rule:          event.Rule,
		RenewalID:     event.RenewalID,
		Trigger:       event.Trigger,
		Error:         event.Error,
	}
	if event.DaysLeft != nil {
		data.DaysLeft = *event.DaysLeft
	}
	if event.NotAfter != nil && !event.NotAfter.IsZero() {
		data.NotAfter = event.NotAfter.UTC().Format(time.RFC3339)
	}
	if !event.SentAt.IsZero() {
		data.SentAt = event.SentAt.UTC().Format(time.RFC3339)
	}
	return data
}

// ParseTemplates compiles the optional notification templates. Empty strings
// leave the corresponding field unchanged. Templates execute with a bounded
// buffer; a broken template is rejected at configuration load time rather than
// during an incident.
func ParseTemplates(title, message string) (*Templates, error) {
	t := &Templates{}
	if title != "" {
		parsed, err := template.New("title").Option("missingkey=zero").Parse(title)
		if err != nil {
			return nil, fmt.Errorf("alerts: title_template: %w", err)
		}
		t.title = parsed
	}
	if message != "" {
		parsed, err := template.New("message").Option("missingkey=zero").Parse(message)
		if err != nil {
			return nil, fmt.Errorf("alerts: message_template: %w", err)
		}
		t.message = parsed
	}
	if t.title == nil && t.message == nil {
		return nil, nil
	}
	return t, nil
}

// Apply renders the configured templates into event.
func (t *Templates) Apply(event Event) (Event, error) {
	if t == nil {
		return event, nil
	}
	data := newTemplateData(event)
	if t.title != nil {
		rendered, err := executeTemplate(t.title, data)
		if err != nil {
			return event, fmt.Errorf("alerts: render title_template: %w", err)
		}
		event.Title = rendered
	}
	if t.message != nil {
		rendered, err := executeTemplate(t.message, data)
		if err != nil {
			return event, fmt.Errorf("alerts: render message_template: %w", err)
		}
		event.Message = rendered
	}
	return event, nil
}

func executeTemplate(t *template.Template, data templateData) (string, error) {
	const maxTemplateBytes = 16 << 10
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	if buf.Len() > maxTemplateBytes {
		return "", fmt.Errorf("rendered template exceeds %d bytes", maxTemplateBytes)
	}
	return buf.String(), nil
}
