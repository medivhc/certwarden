package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/store"
)

func seedAlertDB(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	now := time.Now().UTC()
	event := alerts.Event{
		Type:          alerts.EventExpiryWarning,
		Severity:      alerts.SeverityWarning,
		Title:         "certificate expiring",
		CertificateID: "cert_1",
		PrimaryDomain: "example.com",
		Rule:          "30d",
	}
	alert := alerts.Alert{
		Key:           alerts.AlertKey(event),
		Type:          event.Type,
		CertificateID: event.CertificateID,
		Rule:          event.Rule,
		PrimaryDomain: event.PrimaryDomain,
		Severity:      event.Severity,
		Status:        alerts.StatusFiring,
		FirstSeenAt:   now.Add(-time.Hour),
		LastSeenAt:    now,
		UpdatedAt:     now,
		Event:         event,
	}
	if err := st.PutAlert(context.Background(), alert); err != nil {
		t.Fatalf("PutAlert: %v", err)
	}
	return dir
}

func TestAlertsListAndJSON(t *testing.T) {
	dir := seedAlertDB(t)
	ui, out, errOut := newTestUI()
	if err := runAlertsUI(ui, []string{"list", "--data-dir", dir}); err != nil {
		t.Fatalf("alerts list: %v", err)
	}
	got := out.String()
	for _, want := range []string{"alerts: 1 record", "certificate.expiring", "example.com", "30d", `\x00`} {
		if !strings.Contains(got, want) {
			t.Errorf("alerts list output missing %q:\n%s", want, got)
		}
	}
	keyLine := ""
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "key:") {
			keyLine = strings.TrimPrefix(strings.TrimSpace(line), "key: ")
		}
	}
	if want := encodeAlertKey(alerts.AlertKey(alerts.Event{
		Type: alerts.EventExpiryWarning, CertificateID: "cert_1", Rule: "30d",
	})); keyLine != want {
		t.Fatalf("alerts list key = %q, want %q", keyLine, want)
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr: %s", errOut.String())
	}

	ui, out, _ = newTestUI()
	if err := runAlertsUI(ui, []string{"list", "--data-dir", dir, "--json"}); err != nil {
		t.Fatalf("alerts list --json: %v", err)
	}
	var report struct {
		Database string         `json:"database"`
		Count    int            `json:"count"`
		Alerts   []alerts.Alert `json:"alerts"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode: %v\n%s", err, out.String())
	}
	if report.Count != 1 || len(report.Alerts) != 1 || report.Alerts[0].CertificateID != "cert_1" {
		t.Fatalf("report = %+v", report)
	}
}

func TestAlertsAckAndResolve(t *testing.T) {
	dir := seedAlertDB(t)
	ui, out, _ := newTestUI()
	if err := runAlertsUI(ui, []string{"ack", "--data-dir", dir, "--certificate", "cert_1", "--by", "oncall", "--note", "OPS-42", "--json"}); err != nil {
		t.Fatalf("alerts ack: %v", err)
	}
	var ack struct {
		Acknowledged int `json:"acknowledged"`
	}
	if err := json.Unmarshal(out.Bytes(), &ack); err != nil || ack.Acknowledged != 1 {
		t.Fatalf("ack report = %+v, %v", ack, err)
	}

	st, err := store.Open(filepath.Join(dir, "certwarden.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	alert, err := st.GetAlert(context.Background(), alerts.AlertKey(alerts.Event{
		Type: alerts.EventExpiryWarning, CertificateID: "cert_1", Rule: "30d",
	}))
	_ = st.Close()
	if err != nil {
		t.Fatalf("GetAlert: %v", err)
	}
	if alert.Status != alerts.StatusAcknowledged || alert.AckBy != "oncall" || alert.AckNote != "OPS-42" {
		t.Fatalf("alert = %+v", alert)
	}

	ui, out, _ = newTestUI()
	if err := runAlertsUI(ui, []string{"resolve", "--data-dir", dir, "--key", alert.Key, "--reason", "renewed", "--json"}); err != nil {
		t.Fatalf("alerts resolve: %v", err)
	}
	var resolved struct {
		Resolved int `json:"resolved"`
	}
	if err := json.Unmarshal(out.Bytes(), &resolved); err != nil || resolved.Resolved != 1 {
		t.Fatalf("resolve report = %+v, %v", resolved, err)
	}
}

func TestAlertKeyEscapingRoundTrip(t *testing.T) {
	key := alerts.AlertKey(alerts.Event{
		Type: alerts.EventExpiryWarning, CertificateID: "cert_1", Rule: "30d",
	})
	escaped := encodeAlertKey(key)
	if strings.ContainsRune(escaped, '\x00') {
		t.Fatalf("encodeAlertKey left a raw NUL: %q", escaped)
	}
	if want := `certificate.expiring\x00cert_1\x0030d`; escaped != want {
		t.Fatalf("encodeAlertKey = %q, want %q", escaped, want)
	}
	if got := decodeAlertKey(escaped); got != key {
		t.Fatalf("decodeAlertKey(escaped) = %q, want %q", got, key)
	}
	jsonForm := strings.ReplaceAll(escaped, `\x00`, `\u0000`)
	if got := decodeAlertKey(jsonForm); got != key {
		t.Fatalf("decodeAlertKey(jsonForm) = %q, want %q", got, key)
	}
	if got := decodeAlertKey("  " + escaped + "\n"); got != key {
		t.Fatalf("decodeAlertKey(trim) = %q, want %q", got, key)
	}
}

func TestAlertsCommandsAcceptEscapedKey(t *testing.T) {
	dir := seedAlertDB(t)
	key := encodeAlertKey(alerts.AlertKey(alerts.Event{
		Type: alerts.EventExpiryWarning, CertificateID: "cert_1", Rule: "30d",
	}))

	ui, out, _ := newTestUI()
	if err := runAlertsUI(ui, []string{"ack", "--data-dir", dir, "--key", key, "--by", "oncall", "--json"}); err != nil {
		t.Fatalf("alerts ack --key escaped: %v", err)
	}
	if !strings.Contains(out.String(), `"acknowledged": 1`) {
		t.Fatalf("ack output = %s", out.String())
	}

	ui, out, _ = newTestUI()
	if err := runAlertsUI(ui, []string{"resolve", "--data-dir", dir, "--key", key, "--reason", "renewed", "--json"}); err != nil {
		t.Fatalf("alerts resolve --key escaped: %v", err)
	}
	if !strings.Contains(out.String(), `"resolved": 1`) {
		t.Fatalf("resolve output = %s", out.String())
	}
}

func TestAlertsSilenceCommands(t *testing.T) {
	dir := seedAlertDB(t)
	ui, out, _ := newTestUI()
	if err := runAlertsUI(ui, []string{"silence", "--data-dir", dir, "--certificate", "cert_1", "--for", "2h", "--by", "oncall", "--json"}); err != nil {
		t.Fatalf("alerts silence: %v", err)
	}
	var silence alerts.Silence
	if err := json.Unmarshal(out.Bytes(), &silence); err != nil {
		t.Fatalf("decode silence: %v\n%s", err, out.String())
	}
	if silence.ID == "" || silence.Match.CertificateID != "cert_1" || !silence.Until.After(time.Now()) {
		t.Fatalf("silence = %+v", silence)
	}

	ui, out, _ = newTestUI()
	if err := runAlertsUI(ui, []string{"silences", "--data-dir", dir}); err != nil {
		t.Fatalf("alerts silences: %v", err)
	}
	if !strings.Contains(out.String(), "silences: 1 active") || !strings.Contains(out.String(), "certificate=cert_1") {
		t.Fatalf("silences output = %s", out.String())
	}

	ui, _, _ = newTestUI()
	if err := runAlertsUI(ui, []string{"unsilence", "--data-dir", dir, "--id", silence.ID}); err != nil {
		t.Fatalf("alerts unsilence: %v", err)
	}
	ui, out, _ = newTestUI()
	if err := runAlertsUI(ui, []string{"silences", "--data-dir", dir}); err != nil {
		t.Fatalf("alerts silences after unsilence: %v", err)
	}
	if !strings.Contains(out.String(), "silences: 0 active") {
		t.Fatalf("silences after unsilence = %s", out.String())
	}
}

func TestAlertsCommandsValidateInput(t *testing.T) {
	dir := seedAlertDB(t)
	cases := [][]string{
		{},
		{"unknown"},
		{"list", "--data-dir", dir, "--status", "gone"},
		{"list", "--data-dir", dir, "--limit", "0"},
		{"ack", "--data-dir", dir},
		{"resolve", "--data-dir", dir},
		{"silence", "--data-dir", dir},
		{"silence", "--data-dir", dir, "--certificate", "cert_1", "--for", "0s"},
		{"silence", "--data-dir", dir, "--certificate", "cert_1", "--until", "tomorrow"},
		{"unsilence", "--data-dir", dir},
		{"list", "--data-dir", dir, "extra"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			ui, _, _ := newTestUI()
			err := runAlertsUI(ui, args)
			if err == nil {
				t.Fatalf("runAlertsUI(%v) succeeded", args)
			}
		})
	}
}
