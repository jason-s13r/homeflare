package homeflare

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Services (hostnames for things that aren't Workers) and rules (redirects
// and path routes in front of any hostname Homeflare serves).

func registerRouting(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/services", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.listServices))
	mux.HandleFunc("GET "+prefix+"/services/candidates", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.serviceCandidates))
	mux.HandleFunc("PUT "+prefix+"/services/{name}", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.putService))
	mux.HandleFunc("DELETE "+prefix+"/services/{name}", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.deleteService))
	mux.HandleFunc("GET "+prefix+"/rules", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.listRules))
	mux.HandleFunc("POST "+prefix+"/rules", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.putRule))
	mux.HandleFunc("PUT "+prefix+"/rules/{id}", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.putRule))
	mux.HandleFunc("DELETE "+prefix+"/rules/{id}", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.deleteRule))
	mux.HandleFunc("POST "+prefix+"/rules/{id}/move", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.moveRule))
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

// A candidate is something on this machine a service could point at.
type candidateAddress struct {
	Upstream string `json:"upstream"`
	Note     string `json:"note"`
	UsedBy   string `json:"used_by,omitempty"` // the service already pointing here
}

type candidateContainer struct {
	podman.Container
	Addresses []candidateAddress `json:"addresses"`
}

// serviceCandidates lists the user's containers (with addresses Caddy can
// reach them at) and their own systemd user services, for the Add service
// picker. Homeflare's own containers are left out.
func (h *handlers) serviceCandidates(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	used := map[string]string{}
	if h.d.Edge != nil {
		for _, s := range h.d.Edge.Services() {
			used[s.Upstream] = s.Name
		}
	}
	out := map[string]any{"containers": []candidateContainer{}, "user_services": []systemdbus.UserService{}}
	if h.d.Podman == nil {
		out["podman_error"] = "Homeflare can't see Podman: run install.sh again to give the platform the Podman socket (podman.socket)."
	} else if list, err := h.d.Podman.Containers(r.Context()); err != nil {
		out["podman_error"] = err.Error()
	} else {
		var cs []candidateContainer
		for _, c := range list {
			if strings.HasPrefix(c.Name, "homeflare-") || c.Pod == "homeflare" {
				continue
			}
			cc := candidateContainer{Container: c, Addresses: []candidateAddress{}}
			onNet := slices.Contains(c.Networks, "homeflare")
			// On a network a pod answers to its name; its members have none.
			byName, shared := c.Name, ""
			if c.PodPorts {
				byName, shared = c.Pod, fmt.Sprintf("; shared by everything in pod %s", c.Pod)
			}
			for _, p := range c.Ports {
				if onNet {
					cc.Addresses = append(cc.Addresses, candidateAddress{Upstream: fmt.Sprintf("%s:%d", byName, p.Container), Note: "by name, on the homeflare network" + shared})
				}
				if p.Host > 0 {
					note := fmt.Sprintf("published port (container %d)%s", p.Container, shared)
					if p.HostIP == "127.0.0.1" || p.HostIP == "::1" {
						note += "; bound to localhost only, so Caddy may not reach it"
					}
					cc.Addresses = append(cc.Addresses, candidateAddress{Upstream: fmt.Sprintf("host.containers.internal:%d", p.Host), Note: note})
				}
			}
			for i := range cc.Addresses {
				cc.Addresses[i].UsedBy = used[cc.Addresses[i].Upstream]
			}
			cs = append(cs, cc)
		}
		if cs != nil {
			out["containers"] = cs
		}
	}
	if units, err := systemdbus.UserServices(r.Context()); err != nil {
		out["systemd_error"] = err.Error()
	} else {
		out["user_services"] = units
	}
	api.OK(w, http.StatusOK, out)
}
