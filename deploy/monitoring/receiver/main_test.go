package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestRecorderAcceptsCertwardenPayload(t *testing.T) {
	dir := t.TempDir()
	rec := &recorder{out: dir}
	body := []byte(`{"schema":"certwarden.alert/v1","severity":"critical","type":"renewal.failed"}`)
	req := httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(body))
	w := httptest.NewRecorder()
	rec.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
	var got summary
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !got.OK || got.Kind != "certwarden" || got.Alerts != 1 {
		t.Fatalf("summary = %+v", got)
	}
	if _, err := os.Stat(got.Stored); err != nil {
		t.Fatalf("stored payload: %v", err)
	}
}

func TestRecorderAcceptsAlertmanagerPayload(t *testing.T) {
	dir := t.TempDir()
	rec := &recorder{out: dir}
	body := []byte(`{"version":"4","status":"firing","alerts":[{"status":"firing","labels":{"alertname":"CertwardenServerDown","tier":"L3"}},{"status":"firing","labels":{"alertname":"CertwardenRenewalFailure","tier":"L2"}}]}`)
	req := httptest.NewRequest(http.MethodPost, "/alerts", bytes.NewReader(body))
	w := httptest.NewRecorder()
	rec.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
	var got summary
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !got.OK || got.Kind != "alertmanager" || got.Alerts != 2 {
		t.Fatalf("summary = %+v", got)
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.Base(got.Stored)))
	if err != nil {
		t.Fatalf("read stored payload: %v", err)
	}
	if !bytes.Equal(data, body) {
		t.Fatalf("stored payload differs from request")
	}
}

func TestRecorderRejectsInvalidJSONAndMethods(t *testing.T) {
	rec := &recorder{out: t.TempDir()}
	req := httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader([]byte("not-json")))
	w := httptest.NewRecorder()
	rec.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON status = %d, want 400", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/hook", nil)
	w = httptest.NewRecorder()
	rec.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", w.Code)
	}
}
