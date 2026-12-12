package cloudflare

// Containers: the part of Cloudflare's /containers API that `wrangler deploy`
// and `wrangler containers` use. Wrangler builds an image with Docker (here
// podman-remote), asks for registry credentials, pushes to the registry in
// CLOUDFLARE_CONTAINER_REGISTRY (Homeflare's, registry.<domain>), uploads
// the Worker, and then creates or changes an "application": the image a
// Durable Object class runs. Homeflare keeps each application and redeploys
// the Worker with a celld `containers` entry for it, so celld deploy pulls
// the image and the fleet starts containers from it. A rollout finishes with
// that redeploy, so applications have no active rollout.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const (
	codeAppNotFound = 1404
	codeAppExists   = 1409
)

// instanceTypes are the names celld takes.
var instanceTypes = map[string]bool{"lite": true, "dev": true, "basic": true, "standard": true, "standard-1": true, "standard-2": true, "standard-3": true, "standard-4": true}

func registerContainers(mux *http.ServeMux, d *api.Deps, h *handlers) {
	c := prefix + "/accounts/{account_id}/containers"
	read := func(f api.Handler) http.HandlerFunc { return d.Require(auth.WorkersScriptsRead, f) }
	edit := func(f api.Handler) http.HandlerFunc { return d.Require(auth.WorkersScriptsEdit, f) }
	mux.HandleFunc("GET "+c+"/me", read(h.containersMe))
	mux.HandleFunc("GET "+c+"/registries", read(h.listRegistries))
	mux.HandleFunc("POST "+c+"/registries/{domain}/credentials", edit(h.registryCredentials))
	mux.HandleFunc("GET "+c+"/applications", read(h.listApplications))
	mux.HandleFunc("POST "+c+"/applications", edit(h.createApplication))
	mux.HandleFunc("GET "+c+"/applications/{id}", read(h.getApplication))
	mux.HandleFunc("PATCH "+c+"/applications/{id}", edit(h.modifyApplication))
	mux.HandleFunc("DELETE "+c+"/applications/{id}", edit(h.deleteApplication))
	mux.HandleFunc("POST "+c+"/applications/{id}/rollouts", edit(h.createRollout))
	mux.HandleFunc("GET "+c+"/applications/{id}/rollouts/{rollout}", read(h.getRollout))
	mux.HandleFunc(c+"/", func(w http.ResponseWriter, r *http.Request) {
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, "Homeflare doesn't have this part of the Containers API.")
	})
}

// containersOn answers for a Homeflare without containers or a registry.
func (h *handlers) containersOn(w http.ResponseWriter, r *http.Request) bool {
	if !h.scriptAccountOK(w, r) {
		return false
	}
	if h.d.Registry == nil {
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, "Containers are off on this Homeflare: set HOMEFLARE_CONTAINERS=on (which runs its registry) and run install.sh. To deploy the Worker without its containers, pass --containers-rollout=none.")
		return false
	}
	return true
}

func (h *handlers) containersMe(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.containersOn(w, r) {
		return
	}
	acct := r.PathValue("account_id")
	// celld enforces its instance types itself; the limits here only keep
	// Wrangler's own checks out of the way.
	api.OK(w, http.StatusOK, map[string]any{
		"external_account_id": acct, "legacy_identity": acct,
		"limits": map[string]any{
			"account_id": acct, "vcpu_per_deployment": 64, "memory_mib_per_deployment": 262144,
			"disk_mb_per_deployment": 1_000_000, "total_vcpu": 1024, "total_memory_mib": 4194304,
			"node_group": "homeflare", "ipv4s": 0, "network_modes": []string{"public"},
		},
		"locations": []any{}, "defaults": map[string]any{"vcpus": 1, "memory_mib": 4096},
	})
}

func (h *handlers) listRegistries(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.containersOn(w, r) {
		return
	}
	api.OK(w, http.StatusOK, []map[string]any{{"domain": h.d.Registry.Host, "created_at": h.d.Now().UTC().Format(time.RFC3339)}})
}

func (h *handlers) registryCredentials(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.containersOn(w, r) {
		return
	}
	if domain := r.PathValue("domain"); domain != h.d.Registry.Host {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, fmt.Sprintf("Homeflare's registry is %s; set CLOUDFLARE_CONTAINER_REGISTRY=%s for Wrangler.", h.d.Registry.Host, h.d.Registry.Host))
		return
	}
	var req struct {
		Expiration  int      `json:"expiration_minutes"`
		Permissions []string `json:"permissions"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	ttl := time.Duration(req.Expiration) * time.Minute
	if ttl <= 0 || ttl > 24*time.Hour {
		ttl = 15 * time.Minute
	}
	c := h.d.Registry.Credentials(slices.Contains(req.Permissions, "push"), ttl)
	api.OK(w, http.StatusOK, map[string]any{
		"account_id": r.PathValue("account_id"), "registry_host": h.d.Registry.Host,
		"username": c.Username, "password": c.Password,
	})
}

func (h *handlers) applicationView(acct string, c store.ContainerApp) map[string]any {
	cfg := map[string]any{"image": c.Image}
	if c.InstanceType != "" {
		cfg["instance_type"] = c.InstanceType
	}
	return map[string]any{
		"id": c.ID, "name": c.Name, "account_id": acct, "version": c.Version,
		"created_at":    c.CreatedOn.UTC().Format(time.RFC3339),
		"configuration": cfg, "instances": 0, "max_instances": c.MaxInstances,
		"scheduling_policy": "default", "constraints": map[string]any{},
		"durable_objects":   map[string]any{"namespace_id": c.NamespaceID},
		"active_rollout_id": nil,
		"homeflare_worker":  c.App, "homeflare_class": c.Class,
	}
}

func (h *handlers) listApplications(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.containersOn(w, r) {
		return
	}
	name := r.URL.Query().Get("name")
	out := []map[string]any{}
	h.d.Store.View(func(st store.State) {
		list := append([]store.ContainerApp(nil), st.ContainerApps...)
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		for _, c := range list {
			if name == "" || c.Name == name {
				out = append(out, h.applicationView(r.PathValue("account_id"), c))
			}
		}
	})
	api.OK(w, http.StatusOK, out)
}

type applicationRequest struct {
	Name          string `json:"name"`
	Configuration *struct {
		Image        string `json:"image"`
		InstanceType string `json:"instance_type"`
		VCPU         any    `json:"vcpu"`
		MemoryMib    any    `json:"memory_mib"`
	} `json:"configuration"`
	MaxInstances   *int `json:"max_instances"`
	DurableObjects *struct {
		NamespaceID string `json:"namespace_id"`
	} `json:"durable_objects"`
}

// image checks an image is in Homeflare's registry and makes it a full
// reference celld can pull.
func (h *handlers) image(ref string) (string, error) {
	host := h.d.Registry.Host
	if ref == "" {
		return "", fmt.Errorf("configuration.image is required")
	}
	first, _, hasSlash := strings.Cut(ref, "/")
	if hasSlash && (strings.Contains(first, ".") || strings.Contains(first, ":")) {
		if first != host {
			return "", fmt.Errorf("the image %s isn't in Homeflare's registry (%s); push it there (wrangler does with CLOUDFLARE_CONTAINER_REGISTRY=%s)", ref, host, host)
		}
		return ref, nil
	}
	return host + "/" + ref, nil
}

// configuration applies a request's configuration to c.
func (h *handlers) applyConfiguration(c *store.ContainerApp, req applicationRequest) error {
	if req.MaxInstances != nil {
		c.MaxInstances = *req.MaxInstances
	}
	cfg := req.Configuration
	if cfg == nil {
		return nil
	}
	if cfg.Image != "" {
		img, err := h.image(cfg.Image)
		if err != nil {
			return err
		}
		c.Image = img
	}
	switch {
	case cfg.InstanceType != "":
		if !instanceTypes[cfg.InstanceType] {
			return fmt.Errorf("instance_type %q isn't one celld has (lite, basic, standard-1 to standard-4)", cfg.InstanceType)
		}
		c.InstanceType = cfg.InstanceType
	case cfg.VCPU != nil || cfg.MemoryMib != nil:
		return fmt.Errorf("custom vcpu, memory and disk aren't supported on Homeflare; name an instance_type (lite, basic, standard-1 to standard-4)")
	}
	return nil
}

func (h *handlers) createApplication(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.containersOn(w, r) {
		return
	}
	var req applicationRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if req.Name == "" || req.DurableObjects == nil || req.DurableObjects.NamespaceID == "" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "name and durable_objects.namespace_id are required.")
		return
	}
	var ns *namespace
	for _, n := range h.namespaces(r) {
		if namespaceID(n.App, n.Class) == req.DurableObjects.NamespaceID {
			ns = &n
			break
		}
	}
	if ns == nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "No Durable Object namespace "+req.DurableObjects.NamespaceID+": deploy the Worker with the class first.")
		return
	}
	now := h.d.Now()
	c := store.ContainerApp{
		ID: auth.NewID(), Name: req.Name, App: ns.App, Class: ns.Class, NamespaceID: req.DurableObjects.NamespaceID,
		Version: 1, CreatedOn: now, ModifiedOn: now,
	}
	if err := h.applyConfiguration(&c, req); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	if c.Image == "" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "configuration.image is required.")
		return
	}
	var failure string
	if err := h.d.Store.Update(func(st *store.State) error {
		for _, x := range st.ContainerApps {
			switch {
			case x.Name == c.Name:
				failure = fmt.Sprintf("An application named %s already exists.", c.Name)
			case x.App == c.App && x.Class == c.Class:
				failure = fmt.Sprintf("The class %s of %s already has an application (%s).", c.Class, c.App, x.Name)
			}
			if failure != "" {
				return nil
			}
		}
		st.ContainerApps = append(st.ContainerApps, c)
		return nil
	}); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if failure != "" {
		api.Fail(w, http.StatusConflict, codeAppExists, failure)
		return
	}
	h.redeploySoon(c.App, "containers")
	api.OK(w, http.StatusOK, h.applicationView(r.PathValue("account_id"), c))
}

func (h *handlers) findApplication(w http.ResponseWriter, r *http.Request) (store.ContainerApp, bool) {
	if !h.containersOn(w, r) {
		return store.ContainerApp{}, false
	}
	var c store.ContainerApp
	found := false
	h.d.Store.View(func(st store.State) {
		for _, x := range st.ContainerApps {
			if x.ID == r.PathValue("id") {
				c, found = x, true
			}
		}
	})
	if !found {
		api.Fail(w, http.StatusNotFound, codeAppNotFound, "Application not found")
	}
	return c, found
}

func (h *handlers) getApplication(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if c, ok := h.findApplication(w, r); ok {
		api.OK(w, http.StatusOK, h.applicationView(r.PathValue("account_id"), c))
	}
}

// changeApplication applies req to the application and redeploys its
// Worker when anything changed.
func (h *handlers) changeApplication(w http.ResponseWriter, r *http.Request, req applicationRequest) (store.ContainerApp, bool) {
	c, ok := h.findApplication(w, r)
	if !ok {
		return c, false
	}
	next := c
	if err := h.applyConfiguration(&next, req); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return c, false
	}
	if next == c {
		return c, true
	}
	next.Version++
	next.ModifiedOn = h.d.Now()
	if err := h.d.Store.Update(func(st *store.State) error {
		for i := range st.ContainerApps {
			if st.ContainerApps[i].ID == c.ID {
				st.ContainerApps[i] = next
			}
		}
		return nil
	}); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return c, false
	}
	h.redeploySoon(next.App, "containers")
	return next, true
}

func (h *handlers) modifyApplication(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req applicationRequest
	if !h.containersOn(w, r) || !api.DecodeJSON(w, r, &req) {
		return
	}
	if c, ok := h.changeApplication(w, r, req); ok {
		api.OK(w, http.StatusOK, h.applicationView(r.PathValue("account_id"), c))
	}
}

func (h *handlers) deleteApplication(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	c, ok := h.findApplication(w, r)
	if !ok {
		return
	}
	if err := h.d.Store.Update(func(st *store.State) error {
		st.ContainerApps = slices.DeleteFunc(st.ContainerApps, func(x store.ContainerApp) bool { return x.ID == c.ID })
		return nil
	}); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	h.redeploySoon(c.App, "containers")
	api.OK(w, http.StatusOK, map[string]any{})
}

func rolloutView(c store.ContainerApp, id string) map[string]any {
	return map[string]any{
		"id": id, "status": "completed", "kind": "full_auto", "strategy": "rolling",
		"target_version": c.Version, "current_version": c.Version,
		"target_configuration": map[string]any{"image": c.Image, "instance_type": c.InstanceType},
		"steps":                []map[string]any{{"id": 1, "step_size": map[string]any{"percentage": 100}, "status": "completed"}},
		"progress":             map[string]any{"total_steps": 1, "current_step": 1, "updated_instances": 0, "total_instances": 0},
		"created_at":           c.ModifiedOn.UTC().Format(time.RFC3339),
		"last_updated_at":      c.ModifiedOn.UTC().Format(time.RFC3339),
	}
}

// createRollout applies a rollout's target configuration at once: the
// Worker is redeployed with it, and new containers start from it.
func (h *handlers) createRollout(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var body struct {
		Target *struct {
			Image        string `json:"image"`
			InstanceType string `json:"instance_type"`
		} `json:"target_configuration"`
	}
	if !h.containersOn(w, r) || !api.DecodeJSON(w, r, &body) {
		return
	}
	var req applicationRequest
	if body.Target != nil {
		req.Configuration = &struct {
			Image        string `json:"image"`
			InstanceType string `json:"instance_type"`
			VCPU         any    `json:"vcpu"`
			MemoryMib    any    `json:"memory_mib"`
		}{Image: body.Target.Image, InstanceType: body.Target.InstanceType}
	}
	if c, ok := h.changeApplication(w, r, req); ok {
		api.OK(w, http.StatusOK, rolloutView(c, fmt.Sprintf("%s-v%d", c.ID, c.Version)))
	}
}

func (h *handlers) getRollout(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if c, ok := h.findApplication(w, r); ok {
		api.OK(w, http.StatusOK, rolloutView(c, r.PathValue("rollout")))
	}
}

// redeployWith redeploys app's current build with its stored settings
// (queue consumers, container applications). An app that isn't deployed
// yet picks them up on its first deploy.
// containerRedeploys collects the redeploys container changes ask for:
// Wrangler updates a Worker's container applications one after another,
// and one redeploy after the last of them does for all.
var containerRedeploys = struct {
	sync.Mutex
	timers map[string]*time.Timer
}{timers: map[string]*time.Timer{}}

// ContainerQuiet is how long after a container change its redeploy waits
// for the next one (shorter in tests).
var ContainerQuiet = 3 * time.Second

// redeploySoon redeploys app once its container changes stop coming. A
// failure is logged (and the Worker keeps its running version).
func (h *handlers) redeploySoon(app, source string) {
	containerRedeploys.Lock()
	defer containerRedeploys.Unlock()
	if t := containerRedeploys.timers[app]; t != nil {
		t.Stop()
	}
	containerRedeploys.timers[app] = time.AfterFunc(ContainerQuiet, func() {
		containerRedeploys.Lock()
		delete(containerRedeploys.timers, app)
		containerRedeploys.Unlock()
		if err := h.redeployWith(context.Background(), app, source); err != nil && h.d.Log != nil {
			h.d.Log.Error("redeploy with the changed containers", "app", app, "err", err)
		}
	})
}

func (h *handlers) redeployWith(ctx context.Context, app, source string) error {
	deployed := false
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			_, deployed = a.Current()
		}
	})
	if !deployed || h.d.Deploy == nil {
		return nil
	}
	_, err := h.d.Deploy.Redeploy(ctx, app, "", source)
	return err
}
