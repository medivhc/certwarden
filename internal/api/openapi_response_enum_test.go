package api

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

// responseEnumExemptions documents response properties that intentionally are
// not closed sets. Every other enum that appears in a response schema must have
// a code-derived expectation in openAPIEnums, so a response-only enum cannot be
// added to the document without wiring it to the Go constants that produce it.
var responseEnumExemptions = map[string]string{
	"AgentRow.last_reload_status": "empty until the agent files its first report, so the field is not a closed set",
}

// TestOpenAPIResponseEnumCoverage walks every response body in docs/openapi.yaml
// (success and error, direct and nested) and checks each enum property against
// openAPIEnums. It closes the gap left by the schema test: that test only looks
// at schemas listed in the expectation table, so a newly published response
// schema with an unvalidated enum would slip through.
func TestOpenAPIResponseEnumCoverage(t *testing.T) {
	doc := loadOpenAPIDoc(t)
	visited := make(map[string]bool)
	seen := make(map[string]bool)

	for path, operations := range doc.Paths {
		for method, operation := range operations {
			for code, response := range operation.Responses {
				resolved, ok := response.resolve(&doc)
				if !ok {
					t.Errorf("%s %s: response %s has an unresolvable $ref %q", method, path, code, response.Ref)
					continue
				}
				for mediaType, media := range resolved.Content {
					if media.Schema == nil {
						continue
					}
					where := fmt.Sprintf("%s %s %s %s", strings.ToUpper(method), path, code, mediaType)
					visitResponseSchema(t, &doc, where, *media.Schema, visited, seen)
				}
			}
		}
	}

	for key, reason := range responseEnumExemptions {
		name, property, ok := strings.Cut(key, ".")
		if !ok {
			t.Fatalf("response enum exemption %q is not schema.property", key)
		}
		if !seen[key] {
			t.Errorf("response enum exemption %q (%s) does not match any enum property in a response", key, reason)
		}
		schema, ok := doc.Components.Schemas[name]
		if !ok {
			t.Errorf("response enum exemption %q references missing schema", key)
			continue
		}
		prop, ok := schema.Properties[property]
		if !ok {
			t.Errorf("response enum exemption %q references missing property", key)
			continue
		}
		resolved, _ := prop.resolve(&doc)
		if len(resolved.Enum) != 0 {
			t.Errorf("%s is exempt (%s) but now documents enum %v; remove the exemption and derive it from Go", key, reason, resolved.Enum)
		}
	}
}

// visitResponseSchema resolves one response schema, records every enum-bearing
// property, and follows nested component references.
func visitResponseSchema(t *testing.T, doc *openAPIDoc, where string, schema openAPISchema, visited, seen map[string]bool) {
	t.Helper()
	if schema.Ref == "" {
		// Inline response objects are not used today. Without a component name
		// there is no stable key for the expectation table, so require a ref.
		if len(schema.Enum) != 0 {
			t.Errorf("%s: inline response enum %v has no component schema to validate", where, schema.Enum)
		}
		return
	}
	name, ok := strings.CutPrefix(schema.Ref, "#/components/schemas/")
	if !ok {
		t.Errorf("%s: unexpected response schema ref %q", where, schema.Ref)
		return
	}
	if visited[name] {
		return
	}
	visited[name] = true
	component, ok := doc.Components.Schemas[name]
	if !ok {
		t.Errorf("%s: response references missing schema %q", where, name)
		return
	}

	for propertyName, property := range component.Properties {
		if property.Ref != "" {
			visitResponseSchema(t, doc, name+"."+propertyName, property, visited, seen)
		}
		if property.Items != nil {
			visitResponseSchema(t, doc, name+"."+propertyName+"[]", *property.Items, visited, seen)
			continue
		}
		resolved, ok := property.resolve(doc)
		if !ok {
			t.Errorf("%s.%s: unresolvable schema ref %q", name, propertyName, property.Ref)
			continue
		}
		key := name + "." + propertyName
		seen[key] = true
		if len(resolved.Enum) == 0 {
			continue
		}
		if _, exempt := responseEnumExemptions[key]; exempt {
			continue
		}
		want, ok := openAPIEnums[name][propertyName]
		if !ok {
			t.Errorf("%s: response documents enum %v but openAPIEnums has no code-derived expectation", key, resolved.Enum)
			continue
		}
		if !sameEnumSet(resolved.Enum, want) {
			t.Errorf("%s: enum = %v, want %v derived from Go constants", key, resolved.Enum, want)
		}
	}
}

// sameEnumSet compares two value sets regardless of order.
func sameEnumSet(got, want []string) bool {
	a := append([]string(nil), got...)
	b := append([]string(nil), want...)
	sort.Strings(a)
	sort.Strings(b)
	return strings.Join(a, ",") == strings.Join(b, ",")
}
