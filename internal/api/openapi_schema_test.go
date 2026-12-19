package api

import (
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/dashboard"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/health"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/recovery"
	"github.com/medivhc/certwarden/pkg/protocol"
)

var timeType = reflect.TypeOf(time.Time{})

// openAPISchemaTypes maps every published component schema to the Go type that
// actually serializes it. A schema with no mapping, or a mapping with no
// schema, fails the contract test so components cannot silently drift.
var openAPISchemaTypes = map[string]reflect.Type{
	"ErrorEnvelope":            reflect.TypeOf(errorEnvelope{}),
	"APIError":                 reflect.TypeOf(protocol.APIError{}),
	"AdminStatus":              reflect.TypeOf(adminStatus{}),
	"AgentList":                reflect.TypeOf(agentList{}),
	"AdminAgent":               reflect.TypeOf(adminAgent{}),
	"AuditList":                reflect.TypeOf(auditList{}),
	"AuditEntry":               reflect.TypeOf(model.AuditEntry{}),
	"Snapshot":                 reflect.TypeOf(protocol.Snapshot{}),
	"Summary":                  reflect.TypeOf(protocol.Summary{}),
	"CertRow":                  reflect.TypeOf(protocol.CertRow{}),
	"AgentCertStatus":          reflect.TypeOf(protocol.AgentCertStatus{}),
	"AgentRow":                 reflect.TypeOf(protocol.AgentRow{}),
	"Renewal":                  reflect.TypeOf(protocol.Renewal{}),
	"CreateAgentRequest":       reflect.TypeOf(createAgentRequest{}),
	"CreateAgentResponse":      reflect.TypeOf(createAgentResponse{}),
	"GrantsRequest":            reflect.TypeOf(grantsRequest{}),
	"GrantsResponse":           reflect.TypeOf(grantsResponse{}),
	"CreateDNSProviderRequest": reflect.TypeOf(addProviderRequest{}),
	"DNSProviderResponse":      reflect.TypeOf(dnsProviderResponse{}),
	"DNSProviderList":          reflect.TypeOf(dnsProviderList{}),
	"CreateDomainRequest":      reflect.TypeOf(addDomainRequest{}),
	"DomainResponse":           reflect.TypeOf(domainResponse{}),
	"DomainList":               reflect.TypeOf(domainList{}),
	"BackupResponse":           reflect.TypeOf(backupResponse{}),
	"VerifyRequest":            reflect.TypeOf(verifyRequest{}),
	"VerifyReport":             reflect.TypeOf(recovery.VerifyReport{}),
	"CertificateResult":        reflect.TypeOf(recovery.CertificateResult{}),
	"CreateOrderRequest":       reflect.TypeOf(createOrderRequest{}),
	"OrderAccepted":            reflect.TypeOf(orderAccepted{}),
	"AdminOrder":               reflect.TypeOf(adminOrder{}),
	"AdminCertificate":         reflect.TypeOf(adminCertificate{}),
	"AdminCertificateList":     reflect.TypeOf(adminCertificateList{}),
	"ContinueOrderRequest":     reflect.TypeOf(continueOrderRequest{}),
	"RenewAccepted":            reflect.TypeOf(renewAccepted{}),
	"RevokeCertificateRequest": reflect.TypeOf(revokeCertificateRequest{}),
	"EnrollRequest":            reflect.TypeOf(protocol.EnrollRequest{}),
	"EnrollResponse":           reflect.TypeOf(protocol.EnrollResponse{}),
	"RefreshRequest":           reflect.TypeOf(protocol.RefreshRequest{}),
	"RefreshResponse":          reflect.TypeOf(protocol.RefreshResponse{}),
	"CertificateMeta":          reflect.TypeOf(protocol.CertificateMeta{}),
	"CertificateList":          reflect.TypeOf(protocol.CertificateList{}),
	"Bundle":                   reflect.TypeOf(protocol.Bundle{}),
	"AgentReport":              reflect.TypeOf(protocol.AgentReport{}),
	"RenewRequest":             reflect.TypeOf(protocol.RenewRequest{}),
	"RenewalResponse":          reflect.TypeOf(protocol.RenewalResponse{}),
	"Readiness":                reflect.TypeOf(health.Response{}),
	"HealthCheckResult":        reflect.TypeOf(health.Result{}),
}

// openAPIRequiredFields is the independent expectation for every component
// schema's required array. Request schemas can be more lenient than the Go type
// (zero values are accepted), which is why this is explicit rather than derived
// from JSON omitempty tags alone.
var openAPIRequiredFields = map[string][]string{
	"ErrorEnvelope":            {"error"},
	"APIError":                 {"code", "message", "request_id"},
	"AdminStatus":              {"version", "time", "uptime_seconds", "agents", "certificates"},
	"AgentList":                {"agents"},
	"AdminAgent":               {"id", "name", "status", "version", "created_at", "grants"},
	"AuditList":                {"entries", "count"},
	"AuditEntry":               {"id", "at", "actor", "action", "target", "detail_json"},
	"Snapshot":                 {"generated_at", "summary", "certificates", "agents"},
	"Summary":                  {"total", "ok", "warning", "critical", "expired", "revoked", "drift"},
	"CertRow":                  {"id", "primary_domain", "names", "issuer", "not_after", "days_left", "state", "current_version", "agents"},
	"AgentCertStatus":          {"agent_id", "agent_name", "last_seen", "installed_version", "fingerprint", "reload_status", "reload_error", "drift"},
	"AgentRow":                 {"id", "name", "version", "last_seen", "installed_certificates", "last_reload_status"},
	"Renewal":                  {"id", "trigger", "status", "scheduled_at"},
	"CreateAgentRequest":       {"name"},
	"CreateAgentResponse":      {"agent_id", "name", "enroll_token", "enroll_expires_at", "grants"},
	"GrantsRequest":            {"grants"},
	"GrantsResponse":           {"agent_id", "grants"},
	"CreateDNSProviderRequest": {"name", "kind"},
	"DNSProviderResponse":      {"name", "kind", "zone", "timeout", "created_at", "updated_at"},
	"DNSProviderList":          {"providers"},
	"CreateDomainRequest":      {"name", "dns_provider"},
	"DomainResponse":           {"name", "zone", "dns_provider", "notes", "created_at"},
	"DomainList":               {"domains"},
	"BackupResponse":           {"out", "format", "created_at", "schema_version", "data_dir", "files", "size_bytes"},
	"VerifyRequest":            {},
	"VerifyReport":             {"ok", "dir", "database_path", "schema_version", "certificates", "signing_keys"},
	"CertificateResult":        {"id", "primary_domain", "version", "not_after", "days_left", "status"},
	"CreateOrderRequest":       {},
	"OrderAccepted":            {"order_id", "status", "names", "challenge_type", "trigger"},
	"AdminOrder":               {"id", "account_id", "names", "challenge_type", "status", "error", "attempts", "idempotency_key", "trigger", "created_at", "updated_at"},
	"AdminCertificate":         {"id", "primary_domain", "key_type", "issuer", "serial", "fingerprint_sha256", "not_before", "not_after", "status", "current_version", "order_id", "created_at", "updated_at"},
	"AdminCertificateList":     {"certificates"},
	"ContinueOrderRequest":     {},
	"RenewAccepted":            {"renewal_id", "certificate_id", "status", "scheduled_at"},
	"RevokeCertificateRequest": {},
	"EnrollRequest":            {"enroll_token", "signing_public_key", "encryption_public_key"},
	"EnrollResponse":           {"agent_id", "refresh_token", "access_token", "access_expires_at", "server_time"},
	"RefreshRequest":           {"refresh_token"},
	"RefreshResponse":          {"refresh_token", "access_token", "access_expires_at", "server_time"},
	"CertificateMeta":          {"id", "primary_domain", "names", "issuer", "not_before", "not_after", "current_version", "fingerprint_sha256", "bundle_etag"},
	"CertificateList":          {"certificates"},
	"Bundle":                   {"schema", "certificate_id", "version", "primary_domain", "names", "issuer", "serial", "not_before", "not_after", "fingerprint_sha256", "chain_pem", "fullchain_pem", "sealed_private_key", "sealed_key_alg", "digest_sha256"},
	"AgentReport":              {"certificate_id", "version", "fingerprint_sha256", "installed_at", "reload_status"},
	"RenewRequest":             {},
	"RenewalResponse":          {"status"},
	"Readiness":                {"status", "time", "uptime_seconds", "checks"},
	"HealthCheckResult":        {"name", "status", "critical", "duration_ms"},
}

// openAPIEnums pins the closed value sets clients rely on. Response and request
// enums are derived from the Go constants that produce or validate them, so a
// new order/renewal/agent state cannot be added without updating the document
// (and vice versa: a documented value that no longer exists fails the build).
// The APIError.code enum is filled from the protocol constants below so the
// error vocabulary has exactly one source of truth.
var openAPIEnums = map[string]map[string][]string{
	"APIError": {
		"code": protocolErrorCodes(),
	},
	"AdminAgent": {
		"status": enumStrings(model.AgentStatuses),
	},
	"CreateDNSProviderRequest": {
		"kind": enumStrings(dns.ProviderKinds),
	},
	"DNSProviderResponse": {
		"kind": enumStrings(dns.ProviderKinds),
	},
	"AdminOrder": {
		"challenge_type": enumStrings(challengeTypes),
		"status":         enumStrings(model.OrderStatuses),
		"trigger":        enumStrings(model.OrderTriggers),
	},
	"AdminCertificate": {
		"status": enumStrings(model.CertificateStatuses),
	},
	"CreateOrderRequest": {
		"challenge": enumStrings(challengeTypes),
		"trigger":   enumStrings(model.OrderTriggers),
	},
	"OrderAccepted": {
		"status":         enumStrings(model.OrderStatuses),
		"challenge_type": enumStrings(challengeTypes),
		"trigger":        enumStrings(model.OrderTriggers),
	},
	"RenewAccepted": {
		"status": enumStrings(model.RenewalStatuses),
	},
	"RenewalResponse": {
		"status": enumStrings(model.RenewalStatuses),
	},
	"AgentReport": {
		"reload_status": protocol.ReloadStatuses,
	},
	"AgentCertStatus": {
		"reload_status": protocol.ReloadStatuses,
	},
	"Readiness": {
		"status": enumStrings(health.Statuses),
	},
	"HealthCheckResult": {
		"status": health.ResultStatuses,
	},
	"CertRow": {
		"state": dashboard.States,
	},
	"Renewal": {
		"trigger": enumStrings(model.RenewalTriggers),
		"status":  enumStrings(model.RenewalStatuses),
	},
}

// enumStrings converts a typed enum slice to the strings OpenAPI uses. It keeps
// the registries typed in their owning package without duplicating literals.
func enumStrings[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = string(value)
	}
	return out
}

func protocolErrorCodes() []string {
	return []string{
		string(protocol.CodeBadRequest),
		string(protocol.CodeUnauthenticated),
		string(protocol.CodeTokenExpired),
		string(protocol.CodeBadSignature),
		string(protocol.CodeDomainNotGranted),
		string(protocol.CodeAgentRevoked),
		string(protocol.CodeNotFound),
		string(protocol.CodeMethodNotAllowed),
		string(protocol.CodeConflict),
		string(protocol.CodeCertificateInvalid),
		string(protocol.CodeRateLimited),
		string(protocol.CodeCAUnavailable),
		string(protocol.CodeDNSUnavailable),
		string(protocol.CodeInternal),
	}
}

// TestOpenAPIComponentSchemasMatchGoTypes is the schema half of the contract
// audit: every documented property must exist on the Go wire type with the same
// JSON type, every Go field must be documented, and required/enum sets must be
// explicit. Route coverage alone cannot catch a renamed JSON tag.
func TestOpenAPIComponentSchemasMatchGoTypes(t *testing.T) {
	doc := loadOpenAPIDoc(t)

	for name := range doc.Components.Schemas {
		if _, ok := openAPISchemaTypes[name]; !ok {
			t.Errorf("schema %q has no Go wire type mapping", name)
		}
	}
	for name, typ := range openAPISchemaTypes {
		schema, ok := doc.Components.Schemas[name]
		if !ok {
			t.Errorf("Go type for %q has no OpenAPI schema", name)
			continue
		}
		assertSchemaMatchesType(t, &doc, name, schema, typ)
		assertRequiredFields(t, name, schema, openAPIRequiredFields[name])
		assertSchemaEnums(t, &doc, name, schema, openAPIEnums[name])
	}

	// decodeJSON uses DisallowUnknownFields for every request body. The
	// published request schemas must say so, otherwise the API is stricter than
	// its own contract.
	for name := range requestSchemaNames() {
		schema, ok := doc.Components.Schemas[name]
		if !ok {
			t.Errorf("request schema %q is not documented", name)
			continue
		}
		if schema.AdditionalProperties == nil || *schema.AdditionalProperties {
			t.Errorf("%s: request schema must set additionalProperties: false to match decodeJSON", name)
		}
	}
}

func requestSchemaNames() map[string]bool {
	out := make(map[string]bool)
	for _, contract := range openAPIContracts {
		if contract.request != nil {
			out[contract.request.schema] = true
		}
	}
	return out
}

func assertSchemaMatchesType(t *testing.T, doc *openAPIDoc, path string, schema openAPISchema, typ reflect.Type) {
	t.Helper()
	resolved, ok := schema.resolve(doc)
	if !ok {
		t.Errorf("%s: unresolvable schema ref %q", path, schema.Ref)
		return
	}
	schema = resolved

	for typ.Kind() == reflect.Ptr {
		typ = typ.Elem()
	}
	if typ == timeType {
		if schema.Type != "string" || schema.Format != "date-time" {
			t.Errorf("%s: schema type/format = %q/%q, want string/date-time", path, schema.Type, schema.Format)
		}
		return
	}

	switch typ.Kind() {
	case reflect.String:
		if schema.Type != "string" {
			t.Errorf("%s: schema type = %q, want string", path, schema.Type)
		}
		if schema.Format != "" {
			t.Errorf("%s: unexpected schema format %q for string", path, schema.Format)
		}
	case reflect.Bool:
		if schema.Type != "boolean" {
			t.Errorf("%s: schema type = %q, want boolean", path, schema.Type)
		}
	case reflect.Int, reflect.Int32, reflect.Int64:
		if schema.Type != "integer" {
			t.Errorf("%s: schema type = %q, want integer", path, schema.Type)
		}
		if typ.Kind() == reflect.Int64 {
			if schema.Format != "int64" {
				t.Errorf("%s: schema format = %q, want int64", path, schema.Format)
			}
		} else if schema.Format != "" {
			t.Errorf("%s: unexpected schema format %q for int", path, schema.Format)
		}
	case reflect.Slice:
		if schema.Type != "array" {
			t.Errorf("%s: schema type = %q, want array", path, schema.Type)
			return
		}
		if schema.Items == nil {
			t.Errorf("%s: array schema has no items", path)
			return
		}
		assertSchemaMatchesType(t, doc, path+"[]", *schema.Items, typ.Elem())
	case reflect.Struct:
		if schema.Type != "object" {
			t.Errorf("%s: schema type = %q, want object", path, schema.Type)
			return
		}
		assertPropertiesMatch(t, doc, path, schema, typ)
	default:
		t.Errorf("%s: unsupported Go kind %s", path, typ.Kind())
	}
}

func assertPropertiesMatch(t *testing.T, doc *openAPIDoc, path string, schema openAPISchema, typ reflect.Type) {
	t.Helper()
	fields := jsonFields(typ)
	if len(fields) != len(schema.Properties) {
		t.Errorf("%s: properties = %v, Go fields = %v", path, sortedKeys(schema.Properties), sortedFieldNames(fields))
	}
	for name, field := range fields {
		prop, ok := schema.Properties[name]
		if !ok {
			t.Errorf("%s: Go field %q is not documented", path, name)
			continue
		}
		assertSchemaMatchesType(t, doc, path+"."+name, prop, field.Type)
	}
	for name := range schema.Properties {
		if _, ok := fields[name]; !ok {
			t.Errorf("%s: documented property %q has no Go field", path, name)
		}
	}
}

func jsonFields(typ reflect.Type) map[string]reflect.StructField {
	out := make(map[string]reflect.StructField, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.PkgPath != "" {
			continue // unexported
		}
		tag := field.Tag.Get("json")
		name := strings.Split(tag, ",")[0]
		if name == "" {
			name = field.Name
		}
		if name == "-" {
			continue
		}
		out[name] = field
	}
	return out
}

func assertRequiredFields(t *testing.T, name string, schema openAPISchema, want []string) {
	t.Helper()
	got := append([]string(nil), schema.Required...)
	sort.Strings(got)
	want = append([]string(nil), want...)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s: required = %v, want %v", name, got, want)
	}
	for _, field := range want {
		if _, ok := schema.Properties[field]; !ok {
			t.Errorf("%s: required field %q is not a documented property", name, field)
		}
	}
}

func assertSchemaEnums(t *testing.T, doc *openAPIDoc, name string, schema openAPISchema, want map[string][]string) {
	t.Helper()
	for propName, prop := range schema.Properties {
		resolved, ok := prop.resolve(doc)
		if !ok {
			t.Errorf("%s.%s: unresolvable schema ref %q", name, propName, prop.Ref)
			continue
		}
		if len(resolved.Enum) == 0 {
			continue
		}
		expected, ok := want[propName]
		if !ok {
			t.Errorf("%s.%s: documents enum %v but the contract table has no expectation", name, propName, resolved.Enum)
			continue
		}
		got := append([]string(nil), resolved.Enum...)
		sort.Strings(got)
		expected = append([]string(nil), expected...)
		sort.Strings(expected)
		if strings.Join(got, ",") != strings.Join(expected, ",") {
			t.Errorf("%s.%s: enum = %v, want %v", name, propName, got, expected)
		}
	}
	for propName := range want {
		if _, ok := schema.Properties[propName]; !ok {
			t.Errorf("%s: enum expectation for missing property %q", name, propName)
		}
	}
}

func sortedKeys[V any](values map[string]V) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func sortedFieldNames(fields map[string]reflect.StructField) []string {
	out := make([]string, 0, len(fields))
	for key := range fields {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
