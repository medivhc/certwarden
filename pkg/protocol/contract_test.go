package protocol_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/pkg/protocol"
)

// TestErrorCodeCoverage locks the complete stable error-code vocabulary. The
// table is intentionally explicit so adding, renaming, or removing a code
// forces a contract review.
func TestErrorCodeCoverage(t *testing.T) {
	codes := []struct {
		name string
		code protocol.ErrorCode
		wire string
	}{
		{"bad request", protocol.CodeBadRequest, "bad_request"},
		{"unauthenticated", protocol.CodeUnauthenticated, "unauthenticated"},
		{"token expired", protocol.CodeTokenExpired, "token_expired"},
		{"bad signature", protocol.CodeBadSignature, "bad_signature"},
		{"domain not granted", protocol.CodeDomainNotGranted, "domain_not_granted"},
		{"agent revoked", protocol.CodeAgentRevoked, "agent_revoked"},
		{"not found", protocol.CodeNotFound, "not_found"},
		{"method not allowed", protocol.CodeMethodNotAllowed, "method_not_allowed"},
		{"conflict", protocol.CodeConflict, "conflict"},
		{"certificate invalid", protocol.CodeCertificateInvalid, "certificate_invalid"},
		{"rate limited", protocol.CodeRateLimited, "rate_limited"},
		{"ca unavailable", protocol.CodeCAUnavailable, "ca_unavailable"},
		{"dns unavailable", protocol.CodeDNSUnavailable, "dns_unavailable"},
		{"internal", protocol.CodeInternal, "internal_error"},
	}

	pattern := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	seen := make(map[protocol.ErrorCode]string, len(codes))
	for _, tc := range codes {
		t.Run(tc.name, func(t *testing.T) {
			if string(tc.code) != tc.wire {
				t.Fatalf("wire code = %q, want %q", tc.code, tc.wire)
			}
			if !pattern.MatchString(string(tc.code)) {
				t.Fatalf("code %q is not lower snake_case", tc.code)
			}
			if previous, ok := seen[tc.code]; ok {
				t.Fatalf("code %q duplicated by %q", tc.code, previous)
			}
			seen[tc.code] = tc.name

			original := protocol.APIError{
				Code:      tc.code,
				Message:   "request denied",
				RequestID: "req_01JTEST",
			}
			raw, err := json.Marshal(original)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			var decoded protocol.APIError
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if !reflect.DeepEqual(decoded, original) {
				t.Fatalf("round trip = %+v, want %+v", decoded, original)
			}
			want := fmt.Sprintf("%s: request denied (request_id=req_01JTEST)", tc.code)
			if got := original.Error(); got != want {
				t.Fatalf("Error() = %q, want %q", got, want)
			}
		})
	}
	if len(seen) != len(codes) {
		t.Fatalf("covered %d codes, want %d", len(seen), len(codes))
	}
}

func TestAPIErrorWireFormat(t *testing.T) {
	apiErr := &protocol.APIError{
		Code:      protocol.CodeDomainNotGranted,
		Message:   `agent is not granted for "foo.example.com"`,
		RequestID: "req_01JABC",
	}
	raw, err := json.Marshal(apiErr)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"code":"domain_not_granted","message":"agent is not granted for \"foo.example.com\"","request_id":"req_01JABC"}`
	if string(raw) != want {
		t.Fatalf("APIError JSON = %s, want %s", raw, want)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("Unmarshal fields: %v", err)
	}
	assertKeys(t, fields, []string{"code", "message", "request_id"})

	if got, want := (*protocol.APIError)(nil).Error(), ""; got != want {
		t.Fatalf("nil APIError.Error() = %q, want %q", got, want)
	}
	if got, want := (&protocol.APIError{Code: protocol.CodeConflict, Message: "busy"}).Error(), "conflict: busy"; got != want {
		t.Fatalf("Error() without request id = %q, want %q", got, want)
	}
}

// TestWireFieldNames locks the JSON field names consumed by agents and the
// server. A rename is a wire-breaking change even when Go code still compiles.
func TestWireFieldNames(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  []string
	}{
		{"EnrollRequest", protocol.EnrollRequest{}, []string{
			"agent_version", "enroll_token", "encryption_public_key", "name", "signing_public_key",
		}},
		{"EnrollResponse", protocol.EnrollResponse{}, []string{
			"access_expires_at", "access_token", "agent_id", "refresh_token", "server_time",
		}},
		{"RefreshRequest", protocol.RefreshRequest{}, []string{"refresh_token"}},
		{"RefreshResponse", protocol.RefreshResponse{}, []string{
			"access_expires_at", "access_token", "refresh_token", "server_time",
		}},
		{"RenewRequest", protocol.RenewRequest{}, []string{"days_left", "reason"}},
		{"RenewalResponse", protocol.RenewalResponse{}, []string{"status"}},
		{"CertificateMeta", protocol.CertificateMeta{}, []string{
			"bundle_etag", "current_version", "fingerprint_sha256", "id", "issuer",
			"names", "not_after", "not_before", "primary_domain",
		}},
		{"CertificateList", protocol.CertificateList{}, []string{"certificates"}},
		{"Bundle", protocol.Bundle{}, []string{
			"certificate_id", "chain_pem", "digest_sha256", "fingerprint_sha256", "fullchain_pem",
			"issuer", "names", "not_after", "not_before", "primary_domain", "schema",
			"sealed_key_alg", "sealed_private_key", "serial", "version",
		}},
		{"AgentReport", protocol.AgentReport{}, []string{
			"certificate_id", "fingerprint_sha256", "installed_at", "reload_error",
			"reload_status", "version",
		}},
		{"HookEvent", protocol.HookEvent{}, []string{
			"cert_path", "certificate_id", "chain_path", "fingerprint", "fullchain_path",
			"key_path", "names", "not_after", "staging", "type",
		}},
		{"Snapshot", protocol.Snapshot{}, []string{"agents", "certificates", "generated_at", "summary"}},
		{"Summary", protocol.Summary{}, []string{
			"critical", "drift", "expired", "ok", "revoked", "total", "warning",
		}},
		{"CertRow", protocol.CertRow{}, []string{
			"agents", "current_version", "days_left", "id", "issuer", "names",
			"not_after", "primary_domain", "state",
		}},
		{"AgentCertStatus", protocol.AgentCertStatus{}, []string{
			"agent_id", "agent_name", "drift", "fingerprint", "installed_version",
			"last_seen", "reload_error", "reload_status",
		}},
		{"AgentRow", protocol.AgentRow{}, []string{
			"id", "installed_certificates", "last_reload_status", "last_seen", "name", "version",
		}},
		{"Renewal", protocol.Renewal{}, []string{"id", "scheduled_at", "status", "trigger"}},
		{"APIError", protocol.APIError{}, []string{"code", "message", "request_id"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.value)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			assertKeys(t, fields, tc.want)
		})
	}
}

func TestOptionalFieldsOmitted(t *testing.T) {
	started := time.Date(2026, 12, 12, 1, 2, 3, 0, time.UTC)
	finished := started.Add(time.Minute)
	renewal := protocol.Renewal{
		ID:          "ren_01",
		Trigger:     "scheduler",
		Status:      "failed",
		ScheduledAt: started,
		StartedAt:   &started,
		FinishedAt:  &finished,
		Error:       "upstream timeout",
	}
	fields := marshalObject(t, renewal)
	assertKeys(t, fields, []string{
		"error", "finished_at", "id", "scheduled_at", "started_at", "status", "trigger",
	})

	response := protocol.RenewalResponse{RenewalID: "ren_01", Status: "scheduled"}
	fields = marshalObject(t, response)
	assertKeys(t, fields, []string{"renewal_id", "status"})
}

func TestMalformedJSONRejected(t *testing.T) {
	targets := []struct {
		name string
		new  func() any
	}{
		{"EnrollRequest", func() any { return new(protocol.EnrollRequest) }},
		{"EnrollResponse", func() any { return new(protocol.EnrollResponse) }},
		{"RefreshRequest", func() any { return new(protocol.RefreshRequest) }},
		{"RefreshResponse", func() any { return new(protocol.RefreshResponse) }},
		{"RenewRequest", func() any { return new(protocol.RenewRequest) }},
		{"RenewalResponse", func() any { return new(protocol.RenewalResponse) }},
		{"CertificateMeta", func() any { return new(protocol.CertificateMeta) }},
		{"CertificateList", func() any { return new(protocol.CertificateList) }},
		{"Bundle", func() any { return new(protocol.Bundle) }},
		{"AgentReport", func() any { return new(protocol.AgentReport) }},
		{"HookEvent", func() any { return new(protocol.HookEvent) }},
		{"Snapshot", func() any { return new(protocol.Snapshot) }},
		{"APIError", func() any { return new(protocol.APIError) }},
	}
	malformed := []struct {
		name    string
		payload string
	}{
		{"empty", ""},
		{"whitespace", " \n\t"},
		{"truncated object", `{"name":`},
		{"truncated array", `[`},
		{"scalar root", `"text"`},
		{"array root", `[]`},
		{"bad escape", `{"name":"bad\q"}`},
		{"trailing data", `{} {}`},
		{"unclosed string", `{"name":"unterminated}`},
	}
	for _, target := range targets {
		for _, bad := range malformed {
			t.Run(target.name+"/"+bad.name, func(t *testing.T) {
				if err := json.Unmarshal([]byte(bad.payload), target.new()); err == nil {
					t.Fatalf("Unmarshal(%q) succeeded, want error", bad.payload)
				}
			})
		}
	}
}

func TestMalformedFieldTypesRejected(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		target  any
	}{
		{"string into int", `{"days_left":"soon"}`, new(protocol.RenewRequest)},
		{"float into int", `{"version":1.5}`, new(protocol.AgentReport)},
		{"overflow int", `{"days_left":1e100}`, new(protocol.RenewRequest)},
		{"object into string", `{"name":{"nested":true}}`, new(protocol.EnrollRequest)},
		{"string into names", `{"names":"example.com"}`, new(protocol.Bundle)},
		{"bad timestamp", `{"not_after":"2026-13-99T99:99:99Z"}`, new(protocol.CertificateMeta)},
		{"array into time", `{"installed_at":[]}`, new(protocol.AgentReport)},
		{"array into summary", `{"summary":[]}`, new(protocol.Snapshot)},
		{"number into code", `{"code":42}`, new(protocol.APIError)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(tc.payload), tc.target); err == nil {
				t.Fatalf("Unmarshal(%q) succeeded, want error", tc.payload)
			}
		})
	}
}

func TestUnknownAndDuplicateFields(t *testing.T) {
	var req protocol.EnrollRequest
	payload := `{"name":"edge-1","future_field":{"nested":true},"enroll_token":"tok"}`
	if err := json.Unmarshal([]byte(payload), &req); err != nil {
		t.Fatalf("unknown fields must be ignored for forward compatibility: %v", err)
	}
	if req.Name != "edge-1" || req.EnrollToken != "tok" {
		t.Fatalf("decoded = %+v", req)
	}

	var dup protocol.RenewRequest
	if err := json.Unmarshal([]byte(`{"days_left":1,"days_left":2,"reason":"first","reason":"second"}`), &dup); err != nil {
		t.Fatalf("duplicate fields: %v", err)
	}
	if dup.DaysLeft != 2 || dup.Reason != "second" {
		t.Fatalf("duplicate fields decoded as %+v, want last value wins", dup)
	}
}

func TestNullDecodesToZeroValue(t *testing.T) {
	targets := []any{
		new(protocol.EnrollRequest),
		new(protocol.EnrollResponse),
		new(protocol.RefreshRequest),
		new(protocol.RefreshResponse),
		new(protocol.RenewRequest),
		new(protocol.RenewalResponse),
		new(protocol.CertificateMeta),
		new(protocol.CertificateList),
		new(protocol.Bundle),
		new(protocol.AgentReport),
		new(protocol.HookEvent),
		new(protocol.Snapshot),
		new(protocol.APIError),
	}
	for _, target := range targets {
		name := fmt.Sprintf("%T", target)
		t.Run(name, func(t *testing.T) {
			if err := json.Unmarshal([]byte("null"), target); err != nil {
				t.Fatalf("Unmarshal(null): %v", err)
			}
			if !reflect.DeepEqual(reflect.ValueOf(target).Elem().Interface(), reflect.Zero(reflect.TypeOf(target).Elem()).Interface()) {
				t.Fatalf("null decoded to %+v, want zero value", target)
			}
		})
	}
}

func TestTimeFieldsUseRFC3339(t *testing.T) {
	ts := time.Date(2026, 12, 12, 3, 4, 5, 123456789, time.UTC)
	meta := protocol.CertificateMeta{NotBefore: ts, NotAfter: ts.Add(time.Hour)}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"not_before":"2026-12-12T03:04:05.123456789Z"`) {
		t.Fatalf("not_before is not RFC3339Nano: %s", raw)
	}
	var decoded protocol.CertificateMeta
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !decoded.NotBefore.Equal(ts) || !decoded.NotAfter.Equal(ts.Add(time.Hour)) {
		t.Fatalf("times = %s / %s", decoded.NotBefore, decoded.NotAfter)
	}

	offset := `{"not_after":"2026-12-12T08:04:05.123456789+05:00"}`
	if err := json.Unmarshal([]byte(offset), &decoded); err != nil {
		t.Fatalf("offset timestamp: %v", err)
	}
	if !decoded.NotAfter.Equal(ts) {
		t.Fatalf("offset timestamp = %s, want %s", decoded.NotAfter, ts)
	}
}

// TestOversizedFieldsRoundTrip proves that the wire contract is byte-transparent
// for large but valid values; size policy belongs to the HTTP layer, not the
// shared protocol types.
func TestOversizedFieldsRoundTrip(t *testing.T) {
	long := strings.Repeat("x", 1<<20)
	names := make([]string, 4096)
	for i := range names {
		names[i] = fmt.Sprintf("host-%04d.example.com", i)
	}
	bundle := protocol.Bundle{
		Schema:            protocol.BundleSchema,
		CertificateID:     "cert_" + long[:64],
		Version:           42,
		PrimaryDomain:     "example.com",
		Names:             names,
		Issuer:            long,
		Serial:            long,
		NotBefore:         time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC),
		NotAfter:          time.Date(2027, 3, 12, 0, 0, 0, 0, time.UTC),
		FingerprintSHA256: long,
		ChainPEM:          long,
		FullchainPEM:      long,
		SealedPrivateKey:  long,
		SealedKeyAlg:      protocol.SealedKeyAlg,
		DigestSHA256:      long,
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("Marshal oversized bundle: %v", err)
	}
	if len(raw) < 4<<20 {
		t.Fatalf("oversized bundle JSON = %d bytes, want >= 4 MiB", len(raw))
	}
	var decoded protocol.Bundle
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal oversized bundle: %v", err)
	}
	if !reflect.DeepEqual(decoded, bundle) {
		t.Fatal("oversized bundle did not round-trip")
	}

	report := protocol.AgentReport{
		CertificateID:     "cert_01",
		Version:           1,
		FingerprintSHA256: long,
		InstalledAt:       time.Now().UTC(),
		ReloadStatus:      "failed",
		ReloadError:       long + long,
	}
	raw, err = json.Marshal(report)
	if err != nil {
		t.Fatalf("Marshal oversized report: %v", err)
	}
	var reportDecoded protocol.AgentReport
	if err := json.Unmarshal(raw, &reportDecoded); err != nil {
		t.Fatalf("Unmarshal oversized report: %v", err)
	}
	if len(reportDecoded.ReloadError) != 2<<20 || !reportDecoded.InstalledAt.Equal(report.InstalledAt) {
		t.Fatalf("oversized report lost data: len=%d", len(reportDecoded.ReloadError))
	}

	apiErr := protocol.APIError{Code: protocol.CodeBadRequest, Message: long, RequestID: long}
	raw, err = json.Marshal(apiErr)
	if err != nil {
		t.Fatalf("Marshal oversized APIError: %v", err)
	}
	var apiErrDecoded protocol.APIError
	if err := json.Unmarshal(raw, &apiErrDecoded); err != nil {
		t.Fatalf("Unmarshal oversized APIError: %v", err)
	}
	if apiErrDecoded.Message != long || apiErrDecoded.RequestID != long {
		t.Fatal("oversized APIError lost data")
	}
}

func TestConcurrentRequests(t *testing.T) {
	payload := protocol.Bundle{
		Schema:            protocol.BundleSchema,
		CertificateID:     "cert_concurrent",
		Version:           7,
		PrimaryDomain:     "example.com",
		Names:             []string{"example.com", "www.example.com"},
		Issuer:            "letsencrypt",
		Serial:            "01AB",
		NotBefore:         time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC),
		NotAfter:          time.Date(2027, 3, 12, 0, 0, 0, 0, time.UTC),
		FingerprintSHA256: "deadbeef",
		ChainPEM:          "chain",
		FullchainPEM:      "fullchain",
		SealedPrivateKey:  "sealed",
		SealedKeyAlg:      protocol.SealedKeyAlg,
		DigestSHA256:      "digest",
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("Marshal seed: %v", err)
	}
	apiErr := &protocol.APIError{Code: protocol.CodeRateLimited, Message: "slow down", RequestID: "req_concurrent"}

	const workers = 32
	const iterations = 100
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				var decoded protocol.Bundle
				if err := json.Unmarshal(raw, &decoded); err != nil {
					errCh <- fmt.Errorf("worker %d iteration %d: unmarshal: %w", worker, j, err)
					return
				}
				if !reflect.DeepEqual(decoded, payload) {
					errCh <- fmt.Errorf("worker %d iteration %d: decoded payload mismatch", worker, j)
					return
				}
				if _, err := json.Marshal(&payload); err != nil {
					errCh <- fmt.Errorf("worker %d iteration %d: marshal: %w", worker, j, err)
					return
				}
				if got := apiErr.Error(); got != "rate_limited: slow down (request_id=req_concurrent)" {
					errCh <- fmt.Errorf("worker %d iteration %d: Error() = %q", worker, j, got)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}

func TestKeyAndChallengeTypeConstants(t *testing.T) {
	keyTypes := []struct {
		got  protocol.KeyType
		want string
	}{
		{protocol.KeyTypeECDSAP256, "ecdsa-p256"},
		{protocol.KeyTypeRSA2048, "rsa-2048"},
		{protocol.KeyTypeRSA4096, "rsa-4096"},
	}
	for _, tc := range keyTypes {
		if string(tc.got) != tc.want {
			t.Fatalf("key type %q, want %q", tc.got, tc.want)
		}
	}
	challenges := []struct {
		got  protocol.ChallengeType
		want string
	}{
		{protocol.ChallengeDNS01, "dns-01"},
		{protocol.ChallengeHTTP01, "http-01"},
		{protocol.ChallengeTLSALPN01, "tls-alpn-01"},
	}
	for _, tc := range challenges {
		if string(tc.got) != tc.want {
			t.Fatalf("challenge type %q, want %q", tc.got, tc.want)
		}
	}
	if protocol.BundleSchema != "certwarden.bundle/v1" {
		t.Fatalf("BundleSchema = %q", protocol.BundleSchema)
	}
	if protocol.SealedKeyAlg != "x25519-xsalsa20-poly1305-sealedbox" {
		t.Fatalf("SealedKeyAlg = %q", protocol.SealedKeyAlg)
	}
}

// FuzzDecodeWireTypes ensures malformed or adversarial bytes cannot panic a
// consumer that decodes multiple protocol documents from the same payload.
func FuzzDecodeWireTypes(f *testing.F) {
	f.Add([]byte(`{"enroll_token":"tok","name":"edge-1","agent_version":"1.0.0"}`))
	f.Add([]byte(`{"certificate_id":"cert_1","version":1,"reload_status":"ok"}`))
	f.Add([]byte(`{"schema":"certwarden.bundle/v1","certificate_id":"cert_1"}`))
	f.Add([]byte(`{"code":"bad_request","message":"bad","request_id":"req_1"}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"name":`))
	f.Add([]byte{0xff, 0xfe, 0x00, 0x7f})
	f.Fuzz(func(t *testing.T, data []byte) {
		var enroll protocol.EnrollRequest
		_ = json.Unmarshal(data, &enroll)
		var report protocol.AgentReport
		_ = json.Unmarshal(data, &report)
		var bundle protocol.Bundle
		_ = json.Unmarshal(data, &bundle)
		var apiErr protocol.APIError
		_ = json.Unmarshal(data, &apiErr)
	})
}

func marshalObject(t *testing.T, value any) map[string]json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("Unmarshal object: %v", err)
	}
	return fields
}

func assertKeys(t *testing.T, fields map[string]json.RawMessage, want []string) {
	t.Helper()
	got := make([]string, 0, len(fields))
	for key := range fields {
		got = append(got, key)
	}
	sort.Strings(got)
	expected := append([]string(nil), want...)
	sort.Strings(expected)
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("JSON keys = %v, want %v", got, expected)
	}
}
