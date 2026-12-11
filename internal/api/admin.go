package api

import (
	"net/http"

	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/internal/tracing"
)

// AdminAPI is served only on the Unix socket. It is never bound to a network
// address.
type AdminAPI struct {
	Store store.Store
}

// NewAdminAPI constructs the administrative handler set.
func NewAdminAPI(s store.Store) *AdminAPI {
	return &AdminAPI{Store: s}
}

// Routes returns the admin API mux.
func (a *AdminAPI) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/admin/providers", a.AddDNSProvider)
	mux.HandleFunc("POST /v1/admin/domains", a.AddDomain)
	mux.HandleFunc("POST /v1/admin/agents", a.CreateAgent)
	mux.HandleFunc("POST /v1/admin/agents/{id}/revoke", a.RevokeAgent)
	mux.HandleFunc("POST /v1/admin/orders", a.CreateOrder)
	mux.HandleFunc("POST /v1/admin/orders/{id}/continue", a.ContinueOrder)
	mux.HandleFunc("POST /v1/admin/certificates/{id}/renew", a.RenewCertificate)
	mux.HandleFunc("POST /v1/admin/certificates/{id}/revoke", a.RevokeCertificate)
	mux.HandleFunc("POST /v1/admin/dashboard/publish", a.PublishDashboard)
	mux.HandleFunc("POST /v1/admin/backup", a.Backup)
	mux.HandleFunc("POST /v1/admin/verify", a.Verify)
	return tracing.Middleware(mux)
}

// AddDNSProvider implements POST /v1/admin/providers.
func (a *AdminAPI) AddDNSProvider(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// AddDomain implements POST /v1/admin/domains.
func (a *AdminAPI) AddDomain(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// CreateAgent implements POST /v1/admin/agents.
func (a *AdminAPI) CreateAgent(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// RevokeAgent implements POST /v1/admin/agents/{id}/revoke.
func (a *AdminAPI) RevokeAgent(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// CreateOrder implements POST /v1/admin/orders.
func (a *AdminAPI) CreateOrder(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// ContinueOrder implements POST /v1/admin/orders/{id}/continue.
func (a *AdminAPI) ContinueOrder(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// RenewCertificate implements POST /v1/admin/certificates/{id}/renew.
func (a *AdminAPI) RenewCertificate(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// RevokeCertificate implements POST /v1/admin/certificates/{id}/revoke.
func (a *AdminAPI) RevokeCertificate(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// PublishDashboard implements POST /v1/admin/dashboard/publish.
func (a *AdminAPI) PublishDashboard(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// Backup implements POST /v1/admin/backup.
func (a *AdminAPI) Backup(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}

// Verify implements POST /v1/admin/verify.
func (a *AdminAPI) Verify(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w, r)
}
