package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/backup"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/recovery"
	"github.com/medivhc/certwarden/internal/store"
)

func controlPlaneMasterKey(t *testing.T) *cryptox.MasterKey {
	t.Helper()
	key := &cryptox.MasterKey{ID: "v1"}
	for i := range key.Key {
		key.Key[i] = byte(i + 1)
	}
	return key
}

func openControlPlaneStoreAt(t *testing.T, path string) *store.SQLiteStore {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return st
}

func TestAdminProviderUpsertEncryptsConfigAndAudits(t *testing.T) {
	st := openAdminTestStore(t)
	master := controlPlaneMasterKey(t)
	factory := dns.NewFactory()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	a := NewAdminAPI(st)
	a.MasterKey = master
	a.DNSFactory = factory
	a.Now = func() time.Time { return now }

	body := `{"name":"cf","kind":"cloudflare","zone":"example.com","timeout":"5s","api_token":"super-secret-token","api_url":"http://127.0.0.1:1"}`
	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/providers", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("create provider status = %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "super-secret-token") || strings.Contains(rec.Body.String(), "api_token") {
		t.Fatalf("provider response leaks credentials: %s", rec.Body.String())
	}
	var created dnsProviderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode provider response: %v", err)
	}
	if created.Name != "cf" || created.Kind != "cloudflare" || created.Zone != "example.com" || created.Timeout != "5s" {
		t.Fatalf("created provider = %+v", created)
	}
	if !created.CreatedAt.Equal(now) || !created.UpdatedAt.Equal(now) {
		t.Fatalf("provider timestamps = %+v", created)
	}

	row, err := st.GetDNSProvider(context.Background(), "cf")
	if err != nil {
		t.Fatalf("GetDNSProvider: %v", err)
	}
	if !strings.HasPrefix(string(row.ConfigEnc), cryptox.ConfigEnvelopeFormat+"."+master.ID+".") {
		t.Fatalf("config_enc = %q, want encrypted envelope", row.ConfigEnc)
	}
	if strings.Contains(string(row.ConfigEnc), "super-secret-token") {
		t.Fatal("config_enc contains plaintext credential")
	}
	plain, err := master.DecryptConfig("cf", "cloudflare", row.ConfigEnc)
	if err != nil {
		t.Fatalf("DecryptConfig: %v", err)
	}
	var stored dns.ManagedConfig
	if err := json.Unmarshal(plain, &stored); err != nil {
		t.Fatalf("decode stored config: %v", err)
	}
	if stored.APIToken != "super-secret-token" || stored.APIURL != "http://127.0.0.1:1" {
		t.Fatalf("stored config = %+v", stored)
	}
	if _, err := factory.Resolve(context.Background(), "cf"); err != nil {
		t.Fatalf("live factory did not register provider: %v", err)
	}

	now = now.Add(time.Hour)
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/providers",
		`{"name":"cf","kind":"cloudflare","zone":"example.com","timeout":"9s","api_token":"rotated-token","api_url":"http://127.0.0.1:1"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("update provider status = %d body=%s", rec.Code, rec.Body.String())
	}
	var updated dnsProviderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated provider: %v", err)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) || !updated.UpdatedAt.Equal(now) || updated.Timeout != "9s" {
		t.Fatalf("updated provider = %+v, created = %+v", updated, created)
	}

	entries, err := st.ListAudit(context.Background(), store.AuditFilter{Action: "provider.upsert", Target: "cf"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("provider audit entries = %d, want 2: %+v", len(entries), entries)
	}
	for _, entry := range entries {
		if entry.Actor != "alice" || entry.RequestID != "req-audit" {
			t.Fatalf("audit entry = %+v", entry)
		}
	}
}

func TestAdminProviderUpsertValidation(t *testing.T) {
	st := openAdminTestStore(t)
	a := NewAdminAPI(st)
	a.MasterKey = controlPlaneMasterKey(t)

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/providers", `{"name":"cf","kind":"manual","mystery":true}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d body=%s", rec.Code, rec.Body.String())
	}
	cases := []string{
		`{"name":"cf","kind":"bogus"}`,
		`{"name":"cf","kind":"cloudflare","zone":"example.com"}`,
		`{"name":"cf","kind":"cloudflare","api_token":"token"}`,
		`{"name":"cf","kind":"rfc2136","zone":"example.com","nameserver":"127.0.0.1:53"}`,
		`{"name":"cf","kind":"manual","timeout":"-1s"}`,
		`{"name":"-bad","kind":"manual"}`,
	}
	for _, body := range cases {
		rec = httptest.NewRecorder()
		a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/providers", body))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %s status = %d, want 400; response=%s", body, rec.Code, rec.Body.String())
		}
	}

	a.MasterKey = nil
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/providers", `{"name":"m","kind":"manual"}`))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing master key status = %d, want 503", rec.Code)
	}
}

func TestAdminDomainUpsertValidationAndAudit(t *testing.T) {
	st := openAdminTestStore(t)
	a := NewAdminAPI(st)
	a.MasterKey = controlPlaneMasterKey(t)
	now := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/domains",
		`{"name":"api.example.com","zone":"example.com","dns_provider":"cf"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("domain with unknown provider status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/providers", `{"name":"cf","kind":"manual","zone":"example.com"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("seed provider status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/domains",
		`{"name":"API.Example.COM.","zone":"example.com","dns_provider":"cf","notes":"edge"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("create domain status = %d body=%s", rec.Code, rec.Body.String())
	}
	var created domainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode domain response: %v", err)
	}
	if created.Name != "api.example.com" || created.Zone != "example.com" || created.DNSProvider != "cf" || created.Notes != "edge" || !created.CreatedAt.Equal(now) {
		t.Fatalf("created domain = %+v", created)
	}

	now = now.Add(30 * time.Minute)
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/domains",
		`{"name":"api.example.com","zone":"example.com","dns_provider":"cf","notes":"updated"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("update domain status = %d body=%s", rec.Code, rec.Body.String())
	}
	var updated domainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated domain: %v", err)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) || updated.Notes != "updated" {
		t.Fatalf("updated domain = %+v", updated)
	}

	for _, body := range []string{
		`{"name":"other.net","zone":"example.com","dns_provider":"cf"}`,
		`{"name":"*.example.com","zone":"*.example.com","dns_provider":"cf"}`,
		`{"name":"api.example.com","zone":"example.com","dns_provider":"missing"}`,
		`{"name":"api.example.com","zone":"example.com","dns_provider":"cf","mystery":true}`,
	} {
		rec = httptest.NewRecorder()
		a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/domains", body))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %s status = %d, want 400; response=%s", body, rec.Code, rec.Body.String())
		}
	}

	entries, err := st.ListAudit(context.Background(), store.AuditFilter{Action: "domain.upsert", Target: "api.example.com"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("domain audit entries = %d, want 2: %+v", len(entries), entries)
	}
	domain, err := st.GetDomain(context.Background(), "api.example.com")
	if err != nil || domain.Notes != "updated" || domain.DNSProvider != "cf" {
		t.Fatalf("stored domain = %+v, %v", domain, err)
	}
}

func tarEntryNames(t *testing.T, archive string) []string {
	t.Helper()
	f, err := os.Open(archive)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var names []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		names = append(names, hdr.Name)
	}
	return names
}

func TestAdminBackupCreatesArchiveAndAudits(t *testing.T) {
	dataDir := t.TempDir()
	st := openControlPlaneStoreAt(t, filepath.Join(dataDir, "certwarden.db"))
	backupDir := filepath.Join(t.TempDir(), "backups")
	now := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)
	a := NewAdminAPI(st)
	a.DataDir = dataDir
	a.BackupDir = backupDir
	a.Now = func() time.Time { return now }

	// Files beside the live database are included; the database itself is
	// replaced by the consistent snapshot, and master.key is never copied.
	for name, body := range map[string]string{
		"certs/cert_123/1/cert.pem": "cert",
		"master.key":                "secret",
	} {
		path := filepath.Join(dataDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	rec := httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/admin/backup", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("backup status = %d body=%s", rec.Code, rec.Body.String())
	}
	var response backupResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode backup response: %v", err)
	}
	if response.Out != filepath.Join(backupDir, "certwarden-20261219T140000Z.tar.gz") {
		t.Fatalf("backup out = %q", response.Out)
	}
	absDataDir, err := filepath.Abs(dataDir)
	if err != nil {
		t.Fatalf("abs data dir: %v", err)
	}
	if response.Format != backup.Format || response.SchemaVersion != 1 || response.Files < 2 || response.SizeBytes <= 0 || response.DataDir != absDataDir || response.CreatedAt.IsZero() {
		t.Fatalf("backup response = %+v", response)
	}
	if _, err := os.Stat(response.Out); err != nil {
		t.Fatalf("backup archive missing: %v", err)
	}
	names := tarEntryNames(t, response.Out)
	joined := strings.Join(names, "\n")
	for _, want := range []string{"snapshot.db", "manifest.json", "certs/cert_123/1/cert.pem"} {
		if !strings.Contains(joined, want) {
			t.Errorf("backup archive missing %s: %v", want, names)
		}
	}
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	for _, banned := range []string{"master.key", "certwarden.db"} {
		if set[banned] {
			t.Errorf("backup archive included %q: %v", banned, names)
		}
	}

	// A second backup at the same timestamp must allocate a unique filename.
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/admin/backup", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("second backup status = %d body=%s", rec.Code, rec.Body.String())
	}
	var second backupResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode second backup response: %v", err)
	}
	if second.Out == response.Out {
		t.Fatalf("second backup reused %q", second.Out)
	}

	entries, err := st.ListAudit(context.Background(), store.AuditFilter{Action: "backup.create", Target: response.Out})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("backup audit entries = %d, want 1", len(entries))
	}

	unconfigured := NewAdminAPI(st)
	rec = httptest.NewRecorder()
	unconfigured.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/admin/backup", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured backup status = %d, want 503", rec.Code)
	}
}

func TestAdminVerifyReportsAndAudits(t *testing.T) {
	dataDir := t.TempDir()
	st := openControlPlaneStoreAt(t, filepath.Join(dataDir, "certwarden.db"))
	master := controlPlaneMasterKey(t)
	a := NewAdminAPI(st)
	a.DataDir = dataDir
	a.MasterKey = master

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/admin/verify", bytes.NewBufferString(`{"allow_missing_master_key":false}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Actor", "alice")
	req.Header.Set("X-Request-ID", "req-verify")
	a.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify status = %d body=%s", rec.Code, rec.Body.String())
	}
	var report recovery.VerifyReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode verify report: %v", err)
	}
	if !report.OK || report.SchemaVersion != 2 || report.Certificates == nil || len(report.Certificates) != 0 {
		t.Fatalf("verify report = %+v body=%s", report, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"certificates":[]`) {
		t.Fatalf("verify report certificates serialized as null: %s", rec.Body.String())
	}
	entries, err := st.ListAudit(context.Background(), store.AuditFilter{Action: "verify.run", Target: report.Dir})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(entries) != 1 || entries[0].Actor != "alice" || entries[0].RequestID != "req-verify" {
		t.Fatalf("verify audit entries = %+v", entries)
	}

	// A missing database produces a 200 report with ok=false and the error
	// text, rather than losing the structured report.
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/verify",
		`{"dir":`+mustJSONString(filepath.Join(t.TempDir(), "missing"))+`}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("missing dir verify status = %d body=%s", rec.Code, rec.Body.String())
	}
	var failed recovery.VerifyReport
	if err := json.Unmarshal(rec.Body.Bytes(), &failed); err != nil {
		t.Fatalf("decode failed verify report: %v", err)
	}
	if failed.OK || len(failed.Errors) == 0 {
		t.Fatalf("missing dir report = %+v", failed)
	}

	// Without the server master key the report fails closed unless the caller
	// explicitly opts into a partial drill.
	a.MasterKey = nil
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/verify", `{}`))
	var noKey recovery.VerifyReport
	if err := json.Unmarshal(rec.Body.Bytes(), &noKey); err != nil || rec.Code != http.StatusOK || noKey.OK || len(noKey.Errors) == 0 {
		t.Fatalf("no-key verify = status %d report %+v err %v body=%s", rec.Code, noKey, err, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/verify", `{"allow_missing_master_key":true}`))
	var partial recovery.VerifyReport
	if err := json.Unmarshal(rec.Body.Bytes(), &partial); err != nil || rec.Code != http.StatusOK || !partial.OK {
		t.Fatalf("partial verify = status %d report %+v err %v body=%s", rec.Code, partial, err, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	a.Routes().ServeHTTP(rec, adminRequest(http.MethodPost, "/v1/admin/verify", `{"mystery":true}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown verify field status = %d, want 400", rec.Code)
	}
	unconfigured := NewAdminAPI(nil)
	rec = httptest.NewRecorder()
	unconfigured.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/admin/verify", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured verify status = %d, want 503", rec.Code)
	}
}

func mustJSONString(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

// Keep model imported for compile-time awareness of the response DTO contract.
var _ = model.Domain{}
