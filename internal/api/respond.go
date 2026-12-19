package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/distribution"
	"github.com/medivhc/certwarden/internal/dns"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type errorEnvelope struct {
	Error protocol.APIError `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if value != nil {
		_ = json.NewEncoder(w).Encode(value)
	}
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code protocol.ErrorCode, message string) {
	requestID := ""
	if r != nil {
		requestID = r.Header.Get("X-Request-ID")
	}
	writeJSON(w, status, errorEnvelope{Error: protocol.APIError{
		Code:      code,
		Message:   message,
		RequestID: requestID,
	}})
}

// writeServiceError maps domain errors onto the stable HTTP error model.
func writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case err == nil:
		return
	case errors.Is(err, auth.ErrTokenExpired):
		writeError(w, r, http.StatusUnauthorized, protocol.CodeTokenExpired, "access token has expired")
	case errors.Is(err, auth.ErrBadSignature), errors.Is(err, auth.ErrNonceReused):
		writeError(w, r, http.StatusUnauthorized, protocol.CodeBadSignature, "request signature is invalid or replayed")
	case errors.Is(err, auth.ErrUnauthenticated):
		writeError(w, r, http.StatusUnauthorized, protocol.CodeUnauthenticated, "authentication failed")
	case errors.Is(err, auth.ErrAgentRevoked):
		writeError(w, r, http.StatusForbidden, protocol.CodeAgentRevoked, "agent is revoked")
	case errors.Is(err, distribution.ErrBadRequest):
		writeError(w, r, http.StatusBadRequest, protocol.CodeBadRequest, err.Error())
	case errors.Is(err, distribution.ErrNotGranted):
		writeError(w, r, http.StatusForbidden, protocol.CodeDomainNotGranted, err.Error())
	case errors.Is(err, distribution.ErrNotFound), errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, protocol.CodeNotFound, "not found")
	case errors.Is(err, distribution.ErrRevoked):
		writeError(w, r, http.StatusGone, protocol.CodeCertificateInvalid, "certificate is revoked")
	case errors.Is(err, distribution.ErrExpired):
		writeError(w, r, http.StatusGone, protocol.CodeCertificateInvalid, "certificate has expired")
	case errors.Is(err, distribution.ErrRateLimited):
		writeError(w, r, http.StatusTooManyRequests, protocol.CodeRateLimited, "renewal is already scheduled or rate limited")
	case errors.Is(err, acme.ErrCAUnavailable):
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeCAUnavailable, "certificate authority is temporarily unavailable")
	case errors.Is(err, dns.ErrProviderNotFound):
		writeError(w, r, http.StatusServiceUnavailable, protocol.CodeDNSUnavailable, "DNS provider is not configured")
	case errors.Is(err, distribution.ErrNotModified):
		w.WriteHeader(http.StatusNotModified)
	default:
		writeError(w, r, http.StatusInternalServerError, protocol.CodeInternal, "internal server error")
	}
}

// isUpstreamUnavailable reports whether err is a documented upstream ACME/DNS
// availability failure that maps to 503 ca_unavailable / dns_unavailable.
func isUpstreamUnavailable(err error) bool {
	return errors.Is(err, acme.ErrCAUnavailable) || errors.Is(err, dns.ErrProviderNotFound)
}

func writeNotImplemented(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusNotImplemented, protocol.CodeBadRequest, "not implemented")
}
