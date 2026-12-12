// Command receiver is a minimal webhook sink for certwarden drills and the
// sample Alertmanager stack. It accepts both certwarden alert payloads and
// Alertmanager webhook v4 notifications, stores each request as a JSON file,
// and exposes /healthz for container health checks.
//
// Usage:
//
//	go run ./deploy/monitoring/receiver -listen 127.0.0.1:19090 -out ./received
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxBodyBytes = 4 << 20

type recorder struct {
	out string
	mu  sync.Mutex
	seq int
}

type summary struct {
	OK      bool   `json:"ok"`
	Kind    string `json:"kind"`
	Alerts  int    `json:"alerts"`
	Stored  string `json:"stored,omitempty"`
	Message string `json:"message,omitempty"`
}

func main() {
	listen := flag.String("listen", "127.0.0.1:19090", "listen address")
	out := flag.String("out", "received", "directory for received payloads")
	flag.Parse()

	if err := os.MkdirAll(*out, 0o700); err != nil {
		log.Fatalf("receiver: create output directory: %v", err)
	}
	rec := &recorder{out: *out}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.Handle("/", rec)

	srv := &http.Server{
		Addr:              *listen,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
	}
	log.Printf("receiver: listening on %s, writing to %s", *listen, *out)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("receiver: %v", err)
	}
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, summary{Message: "POST only"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, maxBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, summary{Message: "read body: " + err.Error()})
		return
	}
	if len(body) > maxBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, summary{Message: "payload too large"})
		return
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		writeJSON(w, http.StatusBadRequest, summary{Message: "invalid JSON: " + err.Error()})
		return
	}
	kind, alerts := classify(doc)
	path, err := r.store(body)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, summary{Message: "store payload: " + err.Error()})
		return
	}
	log.Printf("receiver: stored %s payload with %d alert(s) at %s", kind, alerts, path)
	writeJSON(w, http.StatusOK, summary{OK: true, Kind: kind, Alerts: alerts, Stored: path})
}

func classify(doc map[string]any) (string, int) {
	if schema, _ := doc["schema"].(string); schema == "certwarden.alert/v1" {
		return "certwarden", 1
	}
	if alerts, ok := doc["alerts"].([]any); ok {
		return "alertmanager", len(alerts)
	}
	return "unknown", 0
}

func (r *recorder) store(body []byte) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	path := filepath.Join(r.out, fmt.Sprintf("alert-%s-%04d.json", stamp, r.seq))
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
