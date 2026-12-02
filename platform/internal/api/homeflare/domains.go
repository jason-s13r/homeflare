package homeflare

import (
	"errors"
	"net/http"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func registerDomains(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/apps/{app}/domains", d.Require(auth.WorkersScriptsRead, h.listDomains))
	mux.HandleFunc("PUT "+prefix+"/domains/{hostname}", d.Require(auth.WorkersScriptsEdit, h.putDomain))
	mux.HandleFunc("DELETE "+prefix+"/domains/{hostname}", d.Require(auth.WorkersScriptsEdit, h.deleteDomain))
}

func (h *handlers) domains(app string) []store.Hostname {
	if h.d.Edge == nil {
		return []store.Hostname{}
	}
	out := h.d.Edge.List(app)
	if out == nil {
		out = []store.Hostname{}
	}
	return out
}

func (h *handlers) listDomains(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	api.List(w, h.domains(r.PathValue("app")))
}

type putDomainRequest struct {
	App      string `json:"app"`
	Exposure string `json:"exposure"` // internal | public; empty keeps the current one
}

// putDomain adds or updates a custom domain:
//
//	PUT /homeflare/v1/domains/tessera.example.com {"app": "tessera", "exposure": "public"}
func (h *handlers) putDomain(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.d.Edge == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "custom domains aren't configured on this platform")
		return
	}
	var req putDomainRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	host, err := h.d.Edge.Put(r.Context(), r.PathValue("hostname"), req.App, req.Exposure, "manual")
	if !EdgeError(w, err) {
		return
	}
	var msgs []api.Message
	if host.Status == "error" {
		msgs = append(msgs, api.Message{Code: 10103, Message: host.Error})
	}
	if host.Warning != "" {
		msgs = append(msgs, api.Message{Code: 10105, Message: host.Warning})
	}
	if host.Note != "" {
		msgs = append(msgs, api.Message{Code: 10104, Message: host.Note})
	}
	api.OK(w, http.StatusOK, host, msgs...)
}

func (h *handlers) deleteDomain(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.d.Edge == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "custom domains aren't configured on this platform")
		return
	}
	if !EdgeError(w, h.d.Edge.Delete(r.Context(), r.PathValue("hostname"))) {
		return
	}
	api.OK(w, http.StatusOK, map[string]string{"hostname": r.PathValue("hostname")})
}

// EdgeError writes the response for an edge error and reports whether err was nil.
func EdgeError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, edge.ErrNotFound):
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
	case errors.Is(err, edge.ErrInUse):
		api.Fail(w, http.StatusConflict, api.CodeConflict, err.Error())
	case errors.Is(err, edge.ErrInvalid), errors.Is(err, edge.ErrNoTunnel):
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
	default:
		var msg = err.Error()
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, msg)
	}
	return false
}
