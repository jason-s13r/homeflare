package cloudflare

// Routes and custom domains from `wrangler deploy`. Wrangler publishes them
// after uploading the script: zone routes with PUT .../routes, custom
// domains with a changeset and PUT .../domains/records. Both become Homeflare
// custom domains (source "route"). They're added, not replaced: removing a
// route from the config leaves its domain until it's removed in the Dashboard.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

func registerRoutes(mux *http.ServeMux, d *api.Deps, h *handlers) {
	script := prefix + "/accounts/{account_id}/workers/scripts/{script_name}"
	mux.HandleFunc("GET "+script+"/routes", d.Require(auth.WorkersScriptsRead, h.listScriptRoutes))
	mux.HandleFunc("PUT "+script+"/routes", d.Require(auth.WorkersScriptsEdit, h.putScriptRoutes))
	mux.HandleFunc("POST "+script+"/domains/changeset", d.Require(auth.WorkersScriptsEdit, h.domainChangeset))
	mux.HandleFunc("PUT "+script+"/domains/records", d.Require(auth.WorkersScriptsEdit, h.putDomainRecords))
	records := prefix + "/accounts/{account_id}/workers/domains/records"
	mux.HandleFunc("GET "+records, d.Require(auth.WorkersScriptsRead, h.listDomains))
	mux.HandleFunc("GET "+records+"/{domain_id}", d.Require(auth.WorkersScriptsRead, h.getDomain))
	mux.HandleFunc("GET "+prefix+"/zones", d.Require(auth.WorkersScriptsRead, h.listZones))
	mux.HandleFunc("GET "+prefix+"/zones/{zone}/workers/routes", d.Require(auth.WorkersScriptsRead, h.listZoneRoutes))
	mux.HandleFunc("POST "+prefix+"/zones/{zone}/workers/routes", d.Require(auth.WorkersScriptsEdit, h.createZoneRoute))
}

type routeIn struct {
	Pattern  string `json:"pattern"`
	ZoneID   string `json:"zone_id,omitempty"`
	ZoneName string `json:"zone_name,omitempty"`
}

func (h *handlers) routesApp(w http.ResponseWriter, r *http.Request) (store.App, bool) {
	app, _, ok := h.deployedApp(w, r)
	if !ok {
		return app, false
	}
	if h.d.Edge == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported,
			"Routes need custom domains, which are off on this Homeflare (set HOMEFLARE_EDGE_DIR). The Worker itself was deployed.")
		return app, false
	}
	return app, true
}

func (h *handlers) listScriptRoutes(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, ok := h.routesApp(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, d := range h.d.Edge.List(app.Name) {
		out = append(out, map[string]any{"id": d.ID, "pattern": d.Name + "/*", "script": app.Name, "zone_name": d.ZoneName})
	}
	api.OK(w, http.StatusOK, out)
}

// putScriptRoutes takes Wrangler's routes: ["example.com/*", {"pattern": ...}].
func (h *handlers) putScriptRoutes(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, ok := h.routesApp(w, r)
	if !ok {
		return
	}
	var raw []any
	if !api.DecodeJSON(w, r, &raw) {
		return
	}
	var routes []wrangler.Route
	for _, x := range raw {
		switch v := x.(type) {
		case string:
			routes = append(routes, wrangler.Route{Pattern: v})
		case map[string]any:
			p, _ := v["pattern"].(string)
			z, _ := v["zone_name"].(string)
			routes = append(routes, wrangler.Route{Pattern: p, ZoneName: z})
		}
	}
	warnings := h.d.Edge.FromRoutes(r.Context(), app.Name, routes)
	h.noteWarnings(app.Name, warnings)
	out := []map[string]any{}
	for _, rt := range routes {
		out = append(out, map[string]any{"pattern": rt.Pattern, "script": app.Name})
	}
	msgs := []api.Message{}
	for _, w := range warnings {
		msgs = append(msgs, api.Message{Code: 10105, Message: w})
	}
	api.OK(w, http.StatusOK, out, msgs...)
}

// noteWarnings adds route warnings to the current deployment, where the
// Dashboard shows them (Wrangler doesn't print an API's messages).
func (h *handlers) noteWarnings(app string, warnings []string) {
	if len(warnings) == 0 {
		return
	}
	_ = h.d.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil || len(a.Deployments) == 0 {
			return nil
		}
		dep := &a.Deployments[len(a.Deployments)-1]
		for _, w := range warnings {
			if !contains(dep.Warnings, w) {
				dep.Warnings = append(dep.Warnings, w)
			}
		}
		return nil
	})
}

type originIn struct {
	Hostname string `json:"hostname"`
	ZoneID   string `json:"zone_id"`
	ZoneName string `json:"zone_name"`
}

func originView(d store.Hostname, hostname, app string, modified bool) map[string]any {
	return map[string]any{
		"id": d.ID, "hostname": hostname, "service": d.App, "environment": "production",
		"zone_id": d.ZoneID, "zone_name": d.ZoneName, "modified": modified, "enabled": true, "previews_enabled": false,
	}
}

// domainChangeset tells Wrangler which custom domains are new and which
// already point somewhere (it asks before taking one from another Worker).
func (h *handlers) domainChangeset(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, ok := h.routesApp(w, r)
	if !ok {
		return
	}
	var origins []originIn
	if !api.DecodeJSON(w, r, &origins) {
		return
	}
	added, updated := []map[string]any{}, []map[string]any{}
	for _, o := range origins {
		name := strings.ToLower(strings.TrimSuffix(o.Hostname, "."))
		var existing *store.Hostname
		h.d.Store.View(func(st store.State) {
			if x := st.FindHostname(name); x != nil {
				c := *x
				existing = &c
			}
		})
		if existing == nil {
			added = append(added, map[string]any{"hostname": name, "service": app.Name, "zone_name": o.ZoneName, "previews_enabled": false})
			continue
		}
		updated = append(updated, originView(*existing, name, app.Name, existing.App != app.Name))
	}
	api.OK(w, http.StatusOK, map[string]any{"added": added, "updated": updated, "removed": []any{}, "conflicting": []any{}})
}

func (h *handlers) putDomainRecords(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, ok := h.routesApp(w, r)
	if !ok {
		return
	}
	var req struct {
		OverrideExistingOrigin bool       `json:"override_existing_origin"`
		Origins                []originIn `json:"origins"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	out := []workerDomain{}
	var warnings []string
	for _, o := range req.Origins {
		d, err := h.d.Edge.Put(r.Context(), o.Hostname, app.Name, "", "route")
		if errors.Is(err, edge.ErrInUse) && req.OverrideExistingOrigin {
			// Wrangler confirmed taking it from the other Worker.
			if err = h.d.Edge.Delete(r.Context(), o.Hostname); err == nil {
				d, err = h.d.Edge.Put(r.Context(), o.Hostname, app.Name, "", "route")
			}
		}
		if errors.Is(err, edge.ErrInUse) {
			api.Fail(w, http.StatusConflict, api.CodeConflict, err.Error())
			return
		} else if err != nil {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
			return
		}
		if d.Status == "error" {
			warnings = append(warnings, o.Hostname+": "+d.Error)
		}
		if d.Warning != "" {
			warnings = append(warnings, d.Warning)
		}
		out = append(out, domainView(d))
	}
	h.noteWarnings(app.Name, warnings)
	api.OK(w, http.StatusOK, out)
}

// Zones: Wrangler looks up a zone for each route before publishing it. Homeflare
// routes don't need zone ids (DNS is handled when a domain is added), so any
// name answers with a stable synthetic zone.

func zoneView(acct, name string) map[string]any {
	return map[string]any{
		"id": zoneID(name), "name": name, "status": "active", "paused": false, "type": "full",
		"account": map[string]any{"id": acct}, "homeflare_note": "synthetic zone for Workers routes",
	}
}

func (h *handlers) listZones(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	name := strings.TrimSuffix(strings.ToLower(r.URL.Query().Get("name")), ".")
	if name == "" {
		api.List(w, []map[string]any{})
		return
	}
	var acct string
	h.d.Store.View(func(st store.State) { acct = st.Account.ID })
	api.List(w, []map[string]any{zoneView(acct, name)})
}

func zoneID(name string) string {
	sum := sha256.Sum256([]byte("homeflare-zone:" + name))
	return hex.EncodeToString(sum[:16])
}

// inZone reports whether hostname is name or under a name whose synthetic
// zone id is id.
func inZone(hostname, id string) bool {
	for h := hostname; h != ""; {
		if zoneID(h) == id {
			return true
		}
		i := strings.IndexByte(h, '.')
		if i < 0 {
			break
		}
		h = h[i+1:]
	}
	return false
}

func (h *handlers) listZoneRoutes(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	out := []map[string]any{}
	if h.d.Edge != nil {
		for _, d := range h.d.Edge.List("") {
			if inZone(d.Name, r.PathValue("zone")) {
				out = append(out, map[string]any{"id": d.ID, "pattern": d.Name + "/*", "script": d.App})
			}
		}
	}
	api.List(w, out)
}

func (h *handlers) createZoneRoute(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.d.Edge == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "Routes need custom domains, which are off on this Homeflare (set HOMEFLARE_EDGE_DIR).")
		return
	}
	var req struct {
		Pattern string `json:"pattern"`
		Script  string `json:"script"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	warnings := h.d.Edge.FromRoutes(r.Context(), req.Script, []wrangler.Route{{Pattern: req.Pattern}})
	h.noteWarnings(req.Script, warnings)
	api.OK(w, http.StatusOK, map[string]any{"id": zoneID(req.Pattern), "pattern": req.Pattern, "script": req.Script})
}
