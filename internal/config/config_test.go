package config

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
)

func TestAlertsConfigWebhookDisabled(t *testing.T) {
	webhook, err := (AlertsConfig{}).Webhook()
	if err != nil {
		t.Fatalf("Webhook: %v", err)
	}
	if webhook != nil {
		t.Fatal("Webhook should be nil when webhook_url is empty")
	}
}

func TestAlertsConfigWebhookDefaultsAndHeaders(t *testing.T) {
	gotHeader := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader <- r.Header.Get("X-Certwarden-Token")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	webhook, err := (AlertsConfig{
		WebhookURL: srv.URL,
		Timeout:    "2s",
		Headers:    map[string]string{"X-Certwarden-Token": "token"},
	}).Webhook()
	if err != nil {
		t.Fatalf("Webhook: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = webhook.Close(ctx)
	}()
	if webhook == nil {
		t.Fatal("Webhook is nil")
	}
	if err := webhook.Notify(context.Background(), alerts.Event{Type: alerts.EventRenewalFailed, CertificateID: "cert_1"}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	select {
	case got := <-gotHeader:
		if got != "token" {
			t.Fatalf("header = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("webhook was not delivered")
	}
}

func TestAlertsConfigRejectsBadDuration(t *testing.T) {
	_, err := (AlertsConfig{WebhookURL: "https://example.invalid/hook", MinInterval: "soon"}).Webhook()
	if err == nil {
		t.Fatal("Webhook accepted an invalid min_interval")
	}
}
