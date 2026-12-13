package homeflare

// Containers: a manager for plain Podman containers on the user's socket.
// Homeflare creates them (labelled homeflare.managed=true, with a restart
// policy rather than a systemd unit) and starts, stops, restarts and removes
// them. Everything else on the socket is listed read-only, with what runs
// it: Homeflare itself, a Worker's container (celld), a systemd unit or a
// pod. Output and resources are the Processes pages'.

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
)

var containerNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

func registerContainers(mux *http.ServeMux, d *api.Deps, h *handlers) {
	admin := func(f api.Handler) http.HandlerFunc { return d.RequireRW(auth.SystemRead, auth.SystemEdit, f) }
	mux.HandleFunc("GET "+prefix+"/containers", admin(h.listContainers))
	mux.HandleFunc("POST "+prefix+"/containers", admin(h.createContainer))
	mux.HandleFunc("POST "+prefix+"/containers/{name}/{action}", admin(h.containerAction))
	mux.HandleFunc("DELETE "+prefix+"/containers/{name}", admin(h.deleteContainer))
}

type containerView struct {
	podman.Container
	// Owner says what runs it: "manager" (changeable here), "homeflare",
	// "worker" (a celld container, with Worker and Class), "unit" or "other".
	Owner  string `json:"owner"`
	Worker string `json:"worker,omitempty"`
	Class  string `json:"class,omitempty"`
}

func ownerOf(c podman.Container) containerView {
	v := containerView{Container: c, Owner: "other"}
	switch {
	case c.Managed:
		v.Owner = "manager"
	case c.Labels["celld.class"] != "":
		v.Owner, v.Class = "worker", c.Labels["celld.class"]
		// celld names its node after the runtime container.
		node, _, _ := strings.Cut(c.Labels["celld.node"], ":")
		v.Worker = strings.TrimPrefix(node, "homeflare-runtime-")
	case c.Labels["celld.fence"] != "":
		v.Owner = "worker"
	case strings.HasPrefix(c.Name, "homeflare-"):
		v.Owner = "homeflare"
	case c.Unit != "":
		v.Owner = "unit"
	}
	return v
}

func (h *handlers) podmanOK(w http.ResponseWriter) bool {
	if h.d.Podman == nil {
		api.Fail(w, http.StatusServiceUnavailable, api.CodeUnsupported, "The platform has no Podman socket (HOMEFLARE_PODMAN_SOCKET); install.sh mounts the user's podman.sock.")
		return false
	}
	return true
}

func (h *handlers) listContainers(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.podmanOK(w) {
		return
	}
	list, err := h.d.Podman.Containers(r.Context())
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	out := make([]containerView, 0, len(list))
	for _, c := range list {
		out = append(out, ownerOf(c))
	}
	api.OK(w, http.StatusOK, out)
}

func (h *handlers) createContainer(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.podmanOK(w) {
		return
	}
	var spec podman.Spec
	if !api.DecodeJSON(w, r, &spec) {
		return
	}
	fail := func(msg string) { api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, msg) }
	switch {
	case !containerNameRe.MatchString(spec.Name):
		fail("Container names start with a letter or digit and use letters, digits, _ . and -, up to 63 characters.")
		return
	case strings.HasPrefix(spec.Name, "homeflare-"):
		fail("Names starting homeflare- are Homeflare's own.")
		return
	case strings.TrimSpace(spec.Image) == "":
		fail("An image is required, like docker.io/library/nginx:latest.")
		return
	}
	switch spec.Restart {
	case "", "no", "on-failure", "always", "unless-stopped":
	default:
		fail("restart is no, on-failure, always or unless-stopped.")
		return
	}
	for _, p := range spec.Ports {
		if p.Container < 1 || p.Container > 65535 || p.Host < 0 || p.Host > 65535 {
			fail("Ports are 1 to 65535.")
			return
		}
	}
	for _, v := range spec.Volumes {
		if v.Source == "" || !strings.HasPrefix(v.Dest, "/") {
			fail("Each volume needs a source (a volume name or a host path) and an absolute path in the container.")
			return
		}
	}
	for k := range spec.Labels {
		if k == podman.ManagedLabel || strings.HasPrefix(k, "celld.") || k == "PODMAN_SYSTEMD_UNIT" {
			fail("Label " + k + " is reserved.")
			return
		}
	}
	if err := h.d.Podman.Create(r.Context(), spec); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	h.d.Log.Info("container created", "name", spec.Name, "image", spec.Image)
	api.OK(w, http.StatusOK, map[string]any{"name": spec.Name})
}

// managed finds a container the manager may change.
func (h *handlers) managed(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !h.podmanOK(w) {
		return "", false
	}
	name := r.PathValue("name")
	list, err := h.d.Podman.Containers(r.Context())
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return "", false
	}
	for _, c := range list {
		if c.Name != name {
			continue
		}
		if !c.Managed {
			api.Fail(w, http.StatusForbidden, api.CodeInvalidRequest, "Homeflare didn't create "+name+", so it leaves it alone: manage it where it was made (its unit, pod or Worker).")
			return "", false
		}
		return name, true
	}
	api.Fail(w, http.StatusNotFound, api.CodeNotFound, "No container named "+name)
	return "", false
}

func (h *handlers) containerAction(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	name, ok := h.managed(w, r)
	if !ok {
		return
	}
	action := r.PathValue("action")
	if action != "start" && action != "stop" && action != "restart" {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "Actions are start, stop and restart.")
		return
	}
	if err := h.d.Podman.Act(r.Context(), name, action); err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"name": name, "action": action})
}

func (h *handlers) deleteContainer(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	name, ok := h.managed(w, r)
	if !ok {
		return
	}
	if err := h.d.Podman.Remove(r.Context(), name); err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	h.d.Log.Info("container removed", "name", name)
	api.OK(w, http.StatusOK, map[string]any{"name": name})
}
