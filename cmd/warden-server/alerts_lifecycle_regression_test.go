package main

import (
	"encoding/json"
	"testing"

	"github.com/medivhc/certwarden/internal/alerts"
)

// TestAlertsLifecycleSurvivesReopen drives the operator CLI through a full
// acknowledge → silence → resolve cycle. Each command opens and closes the
// SQLite database itself, so this is the process-restart boundary that a
// long-running serve process relies on: state written by one invocation must be
// visible to the next.
func TestAlertsLifecycleSurvivesReopen(t *testing.T) {
	dir := seedAlertDB(t)
	key := encodeAlertKey(alerts.AlertKey(alerts.Event{
		Type: alerts.EventExpiryWarning, CertificateID: "cert_1", Rule: "30d",
	}))

	run := func(t *testing.T, args ...string) []byte {
		t.Helper()
		ui, out, errOut := newTestUI()
		if err := runAlertsUI(ui, args); err != nil {
			t.Fatalf("alerts %v: %v (stderr=%s)", args, err, errOut.String())
		}
		return out.Bytes()
	}

	ackOut := run(t, "ack", "--data-dir", dir, "--certificate", "cert_1", "--by", "oncall", "--note", "OPS-54", "--json")
	var ack struct {
		Acknowledged int `json:"acknowledged"`
	}
	if err := json.Unmarshal(ackOut, &ack); err != nil || ack.Acknowledged != 1 {
		t.Fatalf("ack report = %+v, %v", ack, err)
	}

	var acknowledged struct {
		Count  int            `json:"count"`
		Alerts []alerts.Alert `json:"alerts"`
	}
	if err := json.Unmarshal(run(t, "list", "--data-dir", dir, "--status", "acknowledged", "--json"), &acknowledged); err != nil {
		t.Fatalf("decode acknowledged list: %v", err)
	}
	if acknowledged.Count != 1 || len(acknowledged.Alerts) != 1 {
		t.Fatalf("acknowledged list = %+v, want one record", acknowledged)
	}
	if got := acknowledged.Alerts[0]; got.Status != alerts.StatusAcknowledged || got.AckBy != "oncall" || got.AckNote != "OPS-54" {
		t.Fatalf("acknowledged alert = %+v", got)
	}

	silenceOut := run(t, "silence", "--data-dir", dir, "--certificate", "cert_1", "--for", "2h", "--by", "oncall", "--note", "maintenance", "--json")
	var silence alerts.Silence
	if err := json.Unmarshal(silenceOut, &silence); err != nil || silence.ID == "" {
		t.Fatalf("silence report = %+v, %v", silence, err)
	}

	var silences struct {
		Count    int              `json:"count"`
		Silences []alerts.Silence `json:"silences"`
	}
	if err := json.Unmarshal(run(t, "silences", "--data-dir", dir, "--json"), &silences); err != nil {
		t.Fatalf("decode silences: %v", err)
	}
	if silences.Count != 1 || len(silences.Silences) != 1 || silences.Silences[0].ID != silence.ID {
		t.Fatalf("silences = %+v, want %s", silences, silence.ID)
	}

	resolveOut := run(t, "resolve", "--data-dir", dir, "--key", key, "--reason", "renewed", "--json")
	var resolved struct {
		Resolved int `json:"resolved"`
	}
	if err := json.Unmarshal(resolveOut, &resolved); err != nil || resolved.Resolved != 1 {
		t.Fatalf("resolve report = %+v, %v", resolved, err)
	}

	var resolvedList struct {
		Count  int            `json:"count"`
		Alerts []alerts.Alert `json:"alerts"`
	}
	if err := json.Unmarshal(run(t, "list", "--data-dir", dir, "--status", "resolved", "--json"), &resolvedList); err != nil {
		t.Fatalf("decode resolved list: %v", err)
	}
	if resolvedList.Count != 1 || len(resolvedList.Alerts) != 1 {
		t.Fatalf("resolved list = %+v, want one record", resolvedList)
	}
	if got := resolvedList.Alerts[0]; got.Status != alerts.StatusResolved || got.ResolveReason != "renewed" {
		t.Fatalf("resolved alert = %+v", got)
	}

	// The ack must not leak back into the firing view after resolution.
	var firing struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(run(t, "list", "--data-dir", dir, "--status", "firing", "--json"), &firing); err != nil {
		t.Fatalf("decode firing list: %v", err)
	}
	if firing.Count != 0 {
		t.Fatalf("firing list = %+v, want empty after resolve", firing)
	}
}
