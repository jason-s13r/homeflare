package cloudflare

// Workflows: Cloudflare's /workflows API. `wrangler deploy` looks each of a
// Worker's workflows up and then registers it (PUT) after the upload; the
// upload itself carries the binding, which becomes a celld `workflows` entry.
// On celld a Workflow's instances are cells in its Worker's fleet, so the
// registry records that Worker as the owner. celld has no REST access to
// instances (it drives them through the binding only), so the instance
// routes answer that clearly instead of 404ing.

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const (
	codeWorkflowNotFound = 10200 // Wrangler treats this as "doesn't exist yet"
	codeWorkflowConflict = 10201
)

var workflowNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,63}$`)

func registerWorkflows(mux *http.ServeMux, d *api.Deps, h *handlers) {
	wf := prefix + "/accounts/{account_id}/workflows"
	read := func(f api.Handler) http.HandlerFunc { return d.Require(auth.WorkersScriptsRead, f) }
	edit := func(f api.Handler) http.HandlerFunc { return d.Require(auth.WorkersScriptsEdit, f) }
	mux.HandleFunc("GET "+wf, read(h.listWorkflows))
	mux.HandleFunc("GET "+wf+"/{name}", read(h.getWorkflow))
	mux.HandleFunc("PUT "+wf+"/{name}", edit(h.putWorkflow))
	mux.HandleFunc("DELETE "+wf+"/{name}", edit(h.deleteWorkflow))
	mux.HandleFunc("GET "+wf+"/{name}/versions", read(h.workflowVersions))
	mux.HandleFunc(wf+"/{name}/instances", read(h.workflowInstances))
	mux.HandleFunc(wf+"/{name}/instances/{rest...}", read(h.workflowInstances))
}

func workflowView(w store.Workflow) map[string]any {
	schedules := []map[string]any{}
	for _, c := range w.Schedules {
		schedules = append(schedules, map[string]any{"cron": c})
	}
	return map[string]any{
		"id": w.ID, "name": w.Name, "script_name": w.App, "class_name": w.ClassName,
		"created_on":  w.CreatedOn.UTC().Format(time.RFC3339),
		"modified_on": w.ModifiedOn.UTC().Format(time.RFC3339),
		"version_id":  w.VersionID,
		// celld has no API for instance counts.
		"instances": map[string]any{},
		"schedules": schedules,
	}
}

func (h *handlers) listWorkflows(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	out := []map[string]any{}
	h.d.Store.View(func(st store.State) {
		list := append([]store.Workflow(nil), st.Workflows...)
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		for _, wf := range list {
			out = append(out, workflowView(wf))
		}
	})
	api.List(w, out)
}

func (h *handlers) findWorkflow(w http.ResponseWriter, r *http.Request) (store.Workflow, bool) {
	if !h.scriptAccountOK(w, r) {
		return store.Workflow{}, false
	}
	var wf store.Workflow
	found := false
	h.d.Store.View(func(st store.State) {
		if p := st.FindWorkflow(r.PathValue("name")); p != nil {
			wf, found = *p, true
		}
	})
	if !found {
		api.Fail(w, http.StatusNotFound, codeWorkflowNotFound, "Workflow not found")
	}
	return wf, found
}

func (h *handlers) getWorkflow(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if wf, ok := h.findWorkflow(w, r); ok {
		api.OK(w, http.StatusOK, workflowView(wf))
	}
}

// putWorkflow creates or updates a Workflow for the Worker named in the body.
func (h *handlers) putWorkflow(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	name := r.PathValue("name")
	if !workflowNameRe.MatchString(name) {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "Workflow names use letters, digits, dashes and underscores, up to 64 characters.")
		return
	}
	var req struct {
		ScriptName   string           `json:"script_name"`
		ClassName    string           `json:"class_name"`
		Schedules    []map[string]any `json:"schedules"`
		Jurisdiction string           `json:"jurisdiction"`
		// limits, concurrency and default_retention are accepted and not
		// applied: celld has no per-Workflow limits and keeps finished
		// instances for 30 days.
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if req.ScriptName == "" || req.ClassName == "" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "script_name and class_name are required.")
		return
	}
	var crons []string
	for _, sc := range req.Schedules {
		if c, _ := sc["cron"].(string); c != "" {
			crons = append(crons, c)
		}
	}
	if len(req.Schedules) > 0 {
		// A pool runs them (from the Worker's config, through its cron
		// Worker); celld doesn't.
		inPool := false
		h.d.Store.View(func(st store.State) {
			if a := st.FindApp(req.ScriptName); a != nil {
				inPool = a.Runtime == store.PoolRuntime
			}
		})
		if !inPool {
			api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, fmt.Sprintf("Workflow %s has schedules; celld doesn't run scheduled Workflows. Start it from a Cron Trigger with the binding instead, or run the Worker in a workerd pool.", name))
			return
		}
	}
	if req.Jurisdiction != "" {
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, "Homeflare has no jurisdictions; leave jurisdiction unset.")
		return
	}
	var (
		out      store.Workflow
		failure  string
		notFound bool
		resched  string // the pool to refresh: its cron Workers changed
	)
	now := h.d.Now()
	err := h.d.Store.Update(func(st *store.State) error {
		if st.FindApp(req.ScriptName) == nil {
			notFound = true
			return nil
		}
		a := st.FindApp(req.ScriptName)
		p := st.FindWorkflow(name)
		if p == nil {
			st.Workflows = append(st.Workflows, store.Workflow{
				ID: auth.NewID(), Name: name, App: req.ScriptName, ClassName: req.ClassName,
				VersionID: auth.NewID(), CreatedOn: now, ModifiedOn: now, Schedules: crons,
			})
			out = st.Workflows[len(st.Workflows)-1]
			if len(crons) > 0 {
				resched = a.Pool
			}
			return nil
		}
		if p.App != req.ScriptName {
			failure = fmt.Sprintf("The Workflow %s belongs to the Worker %s; on Homeflare a Workflow's instances live with one Worker. Delete it first to move it.", name, p.App)
			return nil
		}
		if p.ClassName != req.ClassName {
			p.ClassName, p.VersionID = req.ClassName, auth.NewID()
		}
		if !slices.Equal(p.Schedules, crons) {
			p.Schedules = crons
			if a.Runtime == store.PoolRuntime {
				resched = a.Pool
			}
		}
		p.ModifiedOn = now
		out = *p
		return nil
	})
	if err == nil && failure == "" && resched != "" && h.d.Deploy != nil && h.d.Deploy.Pools != nil {
		if perr := h.d.Deploy.Pools.EnsurePool(r.Context(), resched); perr != nil {
			err = fmt.Errorf("schedule Workflow %s in pool %s: %w", name, resched, perr)
		}
	}
	switch {
	case err != nil:
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
	case notFound:
		api.Fail(w, http.StatusNotFound, api.CodeScriptNotFound, "This Worker doesn't exist")
	case failure != "":
		api.Fail(w, http.StatusConflict, codeWorkflowConflict, failure)
	default:
		api.OK(w, http.StatusOK, workflowView(out))
	}
}

// deleteWorkflow forgets the Workflow. Its binding stays in the Worker's
// config until the next deploy, and its instances stay in the fleet.
func (h *handlers) deleteWorkflow(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	wf, ok := h.findWorkflow(w, r)
	if !ok {
		return
	}
	if err := h.d.Store.Update(func(st *store.State) error {
		st.Workflows = slices.DeleteFunc(st.Workflows, func(x store.Workflow) bool { return x.ID == wf.ID })
		return nil
	}); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"status": "ok", "success": nil})
}

func (h *handlers) workflowVersions(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	wf, ok := h.findWorkflow(w, r)
	if !ok {
		return
	}
	api.List(w, []map[string]any{{
		"id": wf.VersionID, "workflow_id": wf.ID, "class_name": wf.ClassName,
		"created_on":  wf.ModifiedOn.UTC().Format(time.RFC3339),
		"modified_on": wf.ModifiedOn.UTC().Format(time.RFC3339),
	}})
}

func (h *handlers) workflowInstances(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if _, ok := h.findWorkflow(w, r); !ok {
		return
	}
	api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, "celld runs Workflow instances through the binding only, so Homeflare can't list or change them over the API yet. Use env.<BINDING>.create(), get() and the instance methods in the Worker.")
}
