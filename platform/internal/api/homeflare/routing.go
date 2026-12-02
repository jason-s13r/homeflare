package homeflare

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Services (hostnames for things that aren't Workers) and rules (redirects
// and path routes in front of any hostname Homeflare serves).

func registerRouting(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/services", d.Require(auth.HomeflareAdmin, h.listServices))
	mux.HandleFunc("PUT "+prefix+"/services/{name}", d.Require(auth.HomeflareAdmin, h.putService))
	mux.HandleFunc("DELETE "+prefix+"/services/{name}", d.Require(auth.HomeflareAdmin, h.deleteService))
	mux.HandleFunc("GET "+prefix+"/rules", d.Require(auth.HomeflareAdmin, h.listRules))
	mux.HandleFunc("POST "+prefix+"/rules", d.Require(auth.HomeflareAdmin, h.putRule))
	mux.HandleFunc("PUT "+prefix+"/rules/{id}", d.Require(auth.HomeflareAdmin, h.putRule))
	mux.HandleFunc("DELETE "+prefix+"/rules/{id}", d.Require(auth.HomeflareAdmin, h.deleteRule))
	mux.HandleFunc("POST "+prefix+"/rules/{id}/move", d.Require(auth.HomeflareAdmin, h.moveRule))
}

func (h *handlers) edge(w http.ResponseWriter) *edge.Service {
	if h.d.Edge == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "custom domains aren't set up on this Homeflare (HOMEFLARE_EDGE_DIR)")
	}
	return h.d.Edge
}

func (h *handlers) listServices(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	e := h.edge(w)
	if e == nil {
		return
	}
	list := e.Services()
	if list == nil {
		list = []store.Hostname{}
	}
	api.OK(w, http.StatusOK, map[string]any{"services": list, "tunnel": e.CanPublish(), "domain": h.d.Config.Domain})
}

func (h *handlers) putService(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	e := h.edge(w)
	if e == nil {
		return
	}
	var in edge.ServiceInput
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	in.Name = r.PathValue("name")
	s, err := e.PutService(r.Context(), in)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, edge.ErrInUse) {
			status = http.StatusConflict
		}
		api.Fail(w, status, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, s)
}

func (h *handlers) deleteService(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	e := h.edge(w)
	if e == nil {
		return
	}
	name := strings.ToLower(r.PathValue("name"))
	found := false
	for _, s := range e.Services() {
		found = found || s.Name == name
	}
	if !found {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such service")
		return
	}
	if err := e.Delete(r.Context(), name); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, nil)
}

func (h *handlers) listRules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	e := h.edge(w)
	if e == nil {
		return
	}
	rules := e.Rules()
	if rules == nil {
		rules = []store.Rule{}
	}
	workers := []string{}
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			workers = append(workers, a.Name)
		}
	})
	hosts := e.ServedHosts()
	if hosts == nil {
		hosts = []string{}
	}
	api.OK(w, http.StatusOK, map[string]any{"rules": rules, "hosts": hosts, "workers": workers})
}

func (h *handlers) putRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	e := h.edge(w)
	if e == nil {
		return
	}
	var in edge.RuleInput
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	rule, err := e.PutRule(r.Context(), r.PathValue("id"), in)
	if errors.Is(err, edge.ErrNotFound) {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such rule")
		return
	}
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, rule)
}

func (h *handlers) deleteRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	e := h.edge(w)
	if e == nil {
		return
	}
	if err := e.DeleteRule(r.Context(), r.PathValue("id")); err != nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such rule")
		return
	}
	api.OK(w, http.StatusOK, nil)
}

// moveRule: {"up": true} moves it one place earlier.
func (h *handlers) moveRule(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	e := h.edge(w)
	if e == nil {
		return
	}
	var req struct {
		Up bool `json:"up"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if err := e.MoveRule(r.Context(), r.PathValue("id"), req.Up); err != nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such rule")
		return
	}
	api.OK(w, http.StatusOK, e.Rules())
}
