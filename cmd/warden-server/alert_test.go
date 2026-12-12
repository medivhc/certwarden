package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

func TestRunAlertTestDeliversSyntheticEvent(t *testing.T) {
	events := make(chan alerts.Event, 1)
	headers := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event alerts.Event
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Errorf("decode event: %v", err)
		}
		events <- event
		headers <- r.Header.Get("X-Test-Token")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	err := runAlertTest([]string{
		"--url", srv.URL,
		"--max-retries", "0",
		"--timeout", "2s",
		"--header", "X-Test-Token: secret",
		"--domain", "alert.example",
		"--days-left", "3",
	})
	if err != nil {
		t.Fatalf("runAlertTest: %v", err)
	}
	select {
	case event := <-events:
		if event.Type != alerts.EventRenewalFailed || event.PrimaryDomain != "alert.example" {
			t.Fatalf("event = %+v", event)
		}
		if event.DaysLeft == nil || *event.DaysLeft != 3 {
			t.Fatalf("days_left = %v", event.DaysLeft)
		}
		if event.Schema != alerts.Schema || event.SentAt.IsZero() {
			t.Fatalf("event missing schema/time: %+v", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("webhook was not delivered")
	}
	if got := <-headers; got != "secret" {
		t.Fatalf("header = %q", got)
	}
}

func TestRunAlertTestRejectsMissingURL(t *testing.T) {
	if err := runAlertTest(nil); err == nil {
		t.Fatal("runAlertTest accepted a missing --url")
	}
}

func TestRunAlertTestScenarioPresets(t *testing.T) {
	cases := []struct {
		scenario     string
		wantType     string
		wantSeverity string
		wantTitle    string
		wantError    string
		wantDays     int
	}{
		{"renewal", alerts.EventRenewalFailed, "error", "certwarden synthetic alert", "synthetic test alert", 5},
		{"expiry", alerts.EventExpiryWarning, "warning", "certificate expiring in 14 days", "", 14},
		{"ca-disconnect", alerts.EventRenewalFailed, "critical", "CA unreachable", "connection timed out", 5},
		{"disk-full", alerts.EventRenewalFailed, "critical", "storage full", "no space left on device", 2},
		{"clock-skew", alerts.EventRenewalFailed, "error", "clock skew", "badNonce", 12},
		{"renewal-storm", alerts.EventRenewalFailed, "error", "renewal storm", "rate limited", 20},
	}
	for _, tc := range cases {
		t.Run(tc.scenario, func(t *testing.T) {
			events := make(chan alerts.Event, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var event alerts.Event
				if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
					t.Errorf("decode event: %v", err)
				}
				events <- event
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()

			if err := runAlertTest([]string{
				"--url", srv.URL,
				"--scenario", tc.scenario,
				"--max-retries", "0",
				"--timeout", "2s",
				"--domain", "drill.example",
			}); err != nil {
				t.Fatalf("runAlertTest: %v", err)
			}
			select {
			case event := <-events:
				if event.Type != tc.wantType {
					t.Fatalf("type = %q, want %q", event.Type, tc.wantType)
				}
				if event.Severity != tc.wantSeverity {
					t.Fatalf("severity = %q, want %q", event.Severity, tc.wantSeverity)
				}
				if !strings.Contains(event.Title, tc.wantTitle) {
					t.Fatalf("title = %q, want substring %q", event.Title, tc.wantTitle)
				}
				if tc.wantError != "" && !strings.Contains(event.Error, tc.wantError) {
					t.Fatalf("error = %q, want substring %q", event.Error, tc.wantError)
				}
				if tc.scenario == "expiry" && event.Rule != "expiring-14d" {
					t.Fatalf("rule = %q, want expiring-14d", event.Rule)
				}
				if event.DaysLeft == nil || *event.DaysLeft != tc.wantDays {
					t.Fatalf("days_left = %v, want %d", event.DaysLeft, tc.wantDays)
				}
				if event.PrimaryDomain != "drill.example" {
					t.Fatalf("domain = %q", event.PrimaryDomain)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("webhook was not delivered")
			}
		})
	}
}

func TestRunAlertTestExplicitFlagsOverrideScenario(t *testing.T) {
	events := make(chan alerts.Event, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event alerts.Event
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Errorf("decode event: %v", err)
		}
		events <- event
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	err := runAlertTest([]string{
		"--url", srv.URL,
		"--scenario", "disk-full",
		"--severity", "error",
		"--days-left", "9",
		"--title", "custom title",
		"--max-retries", "0",
		"--timeout", "2s",
	})
	if err != nil {
		t.Fatalf("runAlertTest: %v", err)
	}
	event := <-events
	if event.Severity != "error" || event.Title != "custom title" {
		t.Fatalf("overrides not applied: %+v", event)
	}
	if event.DaysLeft == nil || *event.DaysLeft != 9 {
		t.Fatalf("days_left = %v, want 9", event.DaysLeft)
	}
	if !strings.Contains(event.Error, "no space left on device") {
		t.Fatalf("scenario error was lost: %q", event.Error)
	}
}

func TestRunAlertTestRepeatUsesUniqueIDs(t *testing.T) {
	var mu sync.Mutex
	var ids []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event alerts.Event
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Errorf("decode event: %v", err)
		}
		mu.Lock()
		ids = append(ids, event.CertificateID)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	err := runAlertTest([]string{
		"--url", srv.URL,
		"--scenario", "renewal-storm",
		"--repeat", "6",
		"--concurrency", "3",
		"--max-retries", "0",
		"--timeout", "2s",
	})
	if err != nil {
		t.Fatalf("runAlertTest: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ids) != 6 {
		t.Fatalf("delivered %d alerts, want 6", len(ids))
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate certificate id %q in %v", id, ids)
		}
		seen[id] = true
	}
}

func TestRunAlertTestRejectsUnknownScenarioAndInvalidBatch(t *testing.T) {
	if err := runAlertTest([]string{"--scenario", "nope", "--dry-run"}); err == nil {
		t.Fatal("runAlertTest accepted an unknown scenario")
	} else if !strings.Contains(err.Error(), "unknown scenario") {
		t.Fatalf("error = %v, want unknown scenario", err)
	}
	if err := runAlertTest([]string{"--dry-run", "--repeat", "2"}); err == nil {
		t.Fatal("runAlertTest accepted --repeat with --dry-run")
	}
	if err := runAlertTest([]string{"--dry-run", "--concurrency", "0"}); err == nil {
		t.Fatal("runAlertTest accepted --concurrency 0")
	}
}

func TestAlertScenarioTableCoversEveryPreset(t *testing.T) {
	table := alertScenarioTable()
	for _, name := range alertScenarioOrder {
		if !strings.Contains(table, name) {
			t.Fatalf("scenario table is missing %q:\n%s", name, table)
		}
	}
	if !strings.Contains(table, alerts.EventRenewalFailed) || !strings.Contains(table, alerts.EventExpiryWarning) {
		t.Fatalf("scenario table does not show both event types:\n%s", table)
	}
}

func TestHeadersFlagParsesColonAndEquals(t *testing.T) {
	headers := headersFlag{}
	if err := headers.Set("Authorization: Bearer token"); err != nil {
		t.Fatalf("Set colon: %v", err)
	}
	if err := headers.Set("X-Trace=abc"); err != nil {
		t.Fatalf("Set equals: %v", err)
	}
	if headers["Authorization"] != "Bearer token" || headers["X-Trace"] != "abc" {
		t.Fatalf("headers = %#v", headers)
	}
	if err := headers.Set("invalid"); err == nil {
		t.Fatal("Set accepted a header without a separator")
	}
}
