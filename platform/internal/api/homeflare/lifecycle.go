package homeflare

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// lifecycle: POST /apps/{app}/start | stop | restart | archive | unarchive.
func (h *handlers) lifecycle(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app := r.PathValue("app")
	var err error
	switch r.PathValue("action") {
	case "start", "unarchive":
		err = h.d.Deploy.Start(r.Context(), app)
	case "archive":
		err = h.d.Deploy.Archive(r.Context(), app)
	case "stop":
		err = h.d.Deploy.Stop(r.Context(), app)
	case "restart":
		err = h.d.Deploy.Restart(r.Context(), app)
	case "runtime":
		// {"runtime": "celld" | "pool" | "pool:<name>"}: move the
		// app and deploy it there.
		var body struct {
			Runtime string `json:"runtime"`
		}
		if derr := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&body); derr != nil {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "body must be {\"runtime\": \"celld\" | \"pool\" | \"pool:<name>\"}")
			return
		}
		err = h.d.Deploy.SetRuntime(r.Context(), app, body.Runtime)
	case "convert":
		// Turn a celld Worker into a workerd pool of its own, with its
		// data: a job, followed with GET /apps/{app}/convert.
		if h.d.Convert == nil {
			api.Fail(w, http.StatusNotImplemented, api.CodeInvalidRequest, "Converting needs the celld runtime and git builds (the builder image)")
			return
		}
		job, cerr := h.d.Convert.StartJSON(app)
		var ue deploy.UserError
		switch {
		case errors.As(cerr, &ue):
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, cerr.Error())
		case cerr != nil:
			api.Fail(w, http.StatusNotFound, api.CodeNotFound, cerr.Error())
		default:
			api.OK(w, http.StatusAccepted, job)
		}
		return
	default:
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "No route for that URI")
		return
	}
	var ue deploy.UserError
	switch {
	case errors.Is(err, deploy.ErrNotFound):
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	case errors.As(err, &ue), errors.Is(err, deploy.ErrNoLifecycle):
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	case err != nil:
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	var a store.App
	h.d.Store.View(func(st store.State) {
		if x := st.FindApp(app); x != nil {
			a = *x
		}
	})
	api.OK(w, http.StatusOK, h.appView(r, a))
}

// convertJob: GET /apps/{app}/convert is the app's latest conversion.
func (h *handlers) convertJob(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.d.Convert != nil {
		if job, ok := h.d.Convert.GetJSON(r.PathValue("app")); ok {
			api.OK(w, http.StatusOK, job)
			return
		}
	}
	api.Fail(w, http.StatusNotFound, api.CodeNotFound, "No conversion of this Worker")
}

// deleteApp: DELETE /apps/{app}?data=true also deletes the fleet's data.
func (h *handlers) deleteApp(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app := r.PathValue("app")
	withData := r.URL.Query().Get("data") == "true"
	if h.d.Builds != nil {
		_ = h.d.Builds.RemoveWebhook(r.Context(), app)
	}
	h.d.Builds.Forget(app)
	res, err := h.d.Deploy.Delete(r.Context(), app, withData)
	if errors.Is(err, deploy.ErrNotFound) {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	}
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if h.d.Telemetry != nil && h.d.Telemetry.Dir != "" {
		_ = os.RemoveAll(filepath.Join(h.d.Telemetry.Dir, app))
	}
	api.OK(w, http.StatusOK, res)
}
