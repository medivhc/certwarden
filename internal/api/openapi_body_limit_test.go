package api

import (
	"fmt"
	"strings"
	"testing"
)

// TestOpenAPIBodyLimitContract keeps the decoder's 1 MiB request-body bound
// visible in the published contract via x-max-body-bytes on every operation
// that accepts a JSON body, and absent from bodyless operations.
func TestOpenAPIBodyLimitContract(t *testing.T) {
	doc := loadOpenAPIDoc(t)
	seen := 0
	for path, methods := range doc.Paths {
		for method, op := range methods {
			if !httpMethods[strings.ToUpper(method)] {
				continue
			}
			key := fmt.Sprintf("%s %s", strings.ToUpper(method), path)
			if op.RequestBody == nil {
				if op.MaxBodyBytes != nil {
					t.Errorf("%s: bodyless operation declares x-max-body-bytes=%d", key, *op.MaxBodyBytes)
				}
				continue
			}
			seen++
			if op.MaxBodyBytes == nil {
				t.Errorf("%s: JSON request body operation is missing x-max-body-bytes", key)
				continue
			}
			if *op.MaxBodyBytes != maxJSONBody {
				t.Errorf("%s: x-max-body-bytes = %d, want %d", key, *op.MaxBodyBytes, maxJSONBody)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no operations with a JSON request body found")
	}
}
