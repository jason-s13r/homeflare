package homeflare

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
)

// Process actions: start, stop and restart the user's own containers and
// service units, and pull a container's image again. Homeflare's
// own containers and Workers' runtimes are left to Homeflare.

func registerProcessActions(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("POST "+prefix+"/processes/{kind}/{name}/actions", d.Require(auth.SystemEdit, h.processAction))
}

// processActionResult says what happened. Image is set by pull and update:
// whether a newer image came, and whether the container runs it now.
type processActionResult struct {
	Action string `json:"action"`
	// Pulled is true when the registry had a newer image than this machine.
	Pulled bool `json:"pulled,omitempty"`
	// Restarted is true when update restarted it to run a newer image.
	Restarted bool `json:"restarted,omitempty"`
	// NewerImage is true when the container still runs an older image than
	// its tag names here: restart it (a Quadlet unit makes a new container),
	// or recreate it if it has no unit.
	NewerImage bool   `json:"newer_image,omitempty"`
	Note       string `json:"note,omitempty"`
}

// ownedByHomeflare: containers and units Homeflare runs itself, which have
// their own controls (Workers, pools, Settings) or would take it down.
func ownedByHomeflare(c podman.Container) bool {
	return strings.HasPrefix(c.Name, "homeflare") || c.Pod == "homeflare" || strings.HasPrefix(c.Unit, "homeflare")
}

func (h *handlers) processAction(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	kind, name := r.PathValue("kind"), r.PathValue("name")
	var in struct {
		Action string `json:"action"`
	}
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	switch kind {
	case "unit":
		switch in.Action {
		case "start", "stop", "restart":
		default:
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "a unit can start, stop or restart")
			return
		}
		units, err := systemdbus.UserServices(ctx)
		if err != nil {
			api.Fail(w, http.StatusServiceUnavailable, api.CodeInternal, err.Error())
			return
		}
		found := false
		for _, u := range units {
			found = found || u.Unit == name
		}
		// Or a unit made from one of the user's Quadlet files (a pod's,
		// say, to start a Quadlet app that's down).
		if !found && h.d.Podman != nil && !strings.HasPrefix(name, "homeflare") {
			if qs, err := h.d.Podman.Quadlets(ctx); err == nil {
				for _, q := range qs {
					found = found || q.Unit == name
				}
			}
		}
		if !found {
			api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such user service: Homeflare controls only the units in ~/.config/systemd/user and those made from your Quadlet files")
			return
		}
		if err := systemdbus.UnitAction(ctx, name, in.Action); err != nil {
			api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
			return
		}
		api.OK(w, http.StatusOK, processActionResult{Action: in.Action})
	case "container":
		if h.d.Podman == nil {
			api.Fail(w, http.StatusServiceUnavailable, api.CodeInternal, "Homeflare can't see Podman")
			return
		}
		c, err := h.findContainer(ctx, name)
		if err != nil {
			api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
			return
		}
		if ownedByHomeflare(c) {
			api.Fail(w, http.StatusForbidden, api.CodeMethodForbidden, c.Name+" is Homeflare's own: control it from its Worker, pool or Settings")
			return
		}
		res, err := h.userContainerAction(ctx, c, in.Action)
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, errBadAction) {
				status = http.StatusBadRequest
			}
			api.Fail(w, status, api.CodeInternal, err.Error())
			return
		}
		api.OK(w, http.StatusOK, res)
	default:
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "kind is container or unit")
	}
}

var errBadAction = errors.New("a container can start, stop, restart, pull or update")

func (h *handlers) findContainer(ctx context.Context, name string) (podman.Container, error) {
	list, err := h.d.Podman.Containers(ctx)
	if err != nil {
		return podman.Container{}, err
	}
	for _, c := range list {
		if c.Name == name {
			return c, nil
		}
	}
	return podman.Container{}, errors.New("no such container")
}

// userContainerAction runs an action on one of the user's containers. One with
// a systemd unit (Quadlet) goes through systemd, so the unit's state stays
// true; others through Podman. update is pull, then restart if a newer
// image came.
func (h *handlers) userContainerAction(ctx context.Context, c podman.Container, action string) (processActionResult, error) {
	out := processActionResult{Action: action}
	// A pod's unit, looked up before the action: once its last container
	// stops, a Quadlet pod stops too (its exit policy), and the container's
	// unit, bound to the pod's, can't start again until the pod's does.
	var podUnit string
	alone := false // the only container in its pod
	if c.Unit != "" && c.Pod != "" {
		podUnit, _ = h.d.Podman.PodUnit(ctx, c.Pod)
		if list, err := h.d.Podman.Containers(ctx); err == nil {
			n := 0
			for _, x := range list {
				if x.Pod == c.Pod {
					n++
				}
			}
			alone = n == 1
		}
	}
	act := func(a string) error {
		if c.Unit == "" {
			return h.d.Podman.Act(ctx, c.Name, a)
		}
		// Restarting a pod's only container is restarting the pod: its
		// unit stops and starts the container with it, and the pod never
		// stops under the container's unit.
		if a == "restart" && alone && podUnit != "" {
			return systemdbus.UnitAction(ctx, podUnit, "restart")
		}
		err := systemdbus.UnitAction(ctx, c.Unit, a)
		if a == "stop" || podUnit == "" {
			return err
		}
		if info, ierr := systemdbus.Inspect(ctx, podUnit); ierr == nil && info.ActiveState == "active" && err == nil {
			return nil
		}
		if perr := systemdbus.UnitAction(ctx, podUnit, "start"); perr != nil {
			return perr
		}
		return systemdbus.UnitAction(ctx, c.Unit, "start")
	}
	switch action {
	case "start", "stop", "restart":
		if err := act(action); err != nil {
			return out, err
		}
		if action == "stop" {
			return out, nil
		}
		return h.checkImage(ctx, c.Name, out), nil
	case "pull", "update":
	default:
		return out, errBadAction
	}
	if strings.HasPrefix(c.Image, "localhost/") || c.Image == "" || strings.HasPrefix(c.Image, "sha256:") {
		out.Note = "Its image was built on this machine, so there's nothing to pull: rebuild it instead."
		return out, nil
	}
	before, _ := h.d.Podman.ImageID(ctx, c.Image)
	id, err := h.d.Podman.PullNewer(ctx, c.Image)
	if err != nil {
		return out, err
	}
	// A newer image may have come in an earlier pull, and the container
	// still runs the one before it.
	out.Pulled = id != "" && id != before
	out.NewerImage = id != "" && id != c.ImageID
	if action == "pull" || !out.NewerImage {
		return out, nil
	}
	if err := act("restart"); err != nil {
		return out, err
	}
	out.Restarted = true
	return h.checkImage(ctx, c.Name, out), nil
}

// checkImage says whether the container (made again by its unit, perhaps)
// now runs the image its tag names.
func (h *handlers) checkImage(ctx context.Context, name string, out processActionResult) processActionResult {
	c, err := h.findContainer(ctx, name)
	if err != nil || c.ImageID == "" {
		return out
	}
	id, err := h.d.Podman.ImageID(ctx, c.Image)
	if err != nil || id == "" {
		return out
	}
	out.NewerImage = id != c.ImageID
	if out.NewerImage {
		if c.Unit == "" {
			out.Note = "It still runs the old image: a restart keeps a container's image, so recreate it to use the new one."
		} else {
			out.Note = "It still runs the old image: its unit restarts the same container rather than making a new one, so recreate it to use the new one."
		}
	}
	return out
}
