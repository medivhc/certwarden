package api

import (
	"net/http"

	"github.com/medivhc/certwarden/internal/errs"
)

func writeNotImplemented(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, errs.ErrNotImplemented.Error(), http.StatusNotImplemented)
}
