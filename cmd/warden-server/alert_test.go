package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
