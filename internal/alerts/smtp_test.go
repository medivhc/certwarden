package alerts

import (
	"context"
	"errors"
	"net/smtp"
	"strings"
	"testing"
	"time"
)

func TestNewSMTPDefaultsAndValidation(t *testing.T) {
	base := SMTPConfig{Host: "smtp.example.com", From: "certwarden@example.com", To: []string{"oncall@example.com"}}
	s, err := NewSMTP(base)
	if err != nil {
		t.Fatalf("NewSMTP: %v", err)
	}
	if s.addr != "smtp.example.com:587" {
		t.Fatalf("addr = %q, want smtp.example.com:587", s.addr)
	}

	cases := map[string]SMTPConfig{
		"missing host":       {From: "a@example.com", To: []string{"b@example.com"}},
		"missing from":       {Host: "smtp.example.com", To: []string{"b@example.com"}},
		"missing recipients": {Host: "smtp.example.com", From: "a@example.com"},
		"bad port":           {Host: "smtp.example.com", Port: 70000, From: "a@example.com", To: []string{"b@example.com"}},
		"bad tls":            {Host: "smtp.example.com", TLS: "ssl", From: "a@example.com", To: []string{"b@example.com"}},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := NewSMTP(cfg); err == nil {
				t.Fatal("NewSMTP accepted invalid config")
			}
		})
	}
}

func TestSMTPNotifyBuildsMessageAndSanitizesHeaders(t *testing.T) {
	var (
		gotAddr string
		gotFrom string
		gotTo   []string
		gotMsg  []byte
	)
	s, err := NewSMTP(SMTPConfig{
		Host: "smtp.example.com",
		From: "certwarden@example.com",
		To:   []string{"oncall@example.com", "security@example.com"},
		Now:  func() time.Time { return time.Date(2026, 12, 12, 1, 2, 3, 0, time.UTC) },
		Send: func(_ context.Context, addr string, _ smtp.Auth, from string, to []string, msg []byte) error {
			gotAddr, gotFrom, gotTo, gotMsg = addr, from, to, append([]byte(nil), msg...)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewSMTP: %v", err)
	}
	days := 7
	notAfter := time.Date(2026, 12, 19, 1, 2, 3, 0, time.UTC)
	event := Event{
		Type:          EventExpiryWarning,
		Severity:      SeverityCritical,
		Title:         "certificate expiring\r\nBcc: attacker@example.com",
		Message:       "line one\nline two",
		CertificateID: "cert_1",
		PrimaryDomain: "example.com",
		Rule:          "expiring-7d",
		NotAfter:      &notAfter,
		DaysLeft:      &days,
	}
	if err := s.Notify(context.Background(), event); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if gotAddr != "smtp.example.com:587" || gotFrom != "certwarden@example.com" {
		t.Fatalf("addr/from = %q/%q", gotAddr, gotFrom)
	}
	if len(gotTo) != 2 {
		t.Fatalf("to = %v", gotTo)
	}
	text := string(gotMsg)
	if strings.Contains(text, "\r\nBcc:") {
		t.Fatalf("header injection was not sanitized:\n%s", text)
	}
	for _, want := range []string{
		"Subject: [certwarden] certificate expiring Bcc: attacker@example.com",
		"Rule: expiring-7d",
		"Days left: 7",
		"Not after: 2026-12-19T01:02:03Z",
		"Event: certificate.expiring",
		"line one\r\nline two",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("message missing %q:\n%s", want, text)
		}
	}
}

func TestSMTPNotifyPropagatesSendError(t *testing.T) {
	s, err := NewSMTP(SMTPConfig{
		Host: "smtp.example.com",
		From: "certwarden@example.com",
		To:   []string{"oncall@example.com"},
		Send: func(context.Context, string, smtp.Auth, string, []string, []byte) error {
			return errors.New("connection refused")
		},
	})
	if err != nil {
		t.Fatalf("NewSMTP: %v", err)
	}
	err = s.Notify(context.Background(), Event{Type: EventExpiryWarning})
	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("Notify error = %v, want connection refused", err)
	}
}

func TestSMTPNotifyRequiresEventType(t *testing.T) {
	s, err := NewSMTP(SMTPConfig{
		Host: "smtp.example.com",
		From: "certwarden@example.com",
		To:   []string{"oncall@example.com"},
		Send: func(context.Context, string, smtp.Auth, string, []string, []byte) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewSMTP: %v", err)
	}
	if err := s.Notify(context.Background(), Event{}); err == nil {
		t.Fatal("Notify accepted an event without a type")
	}
}
