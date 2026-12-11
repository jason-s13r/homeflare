package homeflare

import (
	"encoding/json"
	"net/http"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
)

// The Dashboard's editor and "create a Worker" use these: read the current
// build's files, and deploy changed files as a new build.

func registerSource(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/apps/{app}/source", d.Require(auth.WorkersScriptsRead, h.getSource))
	mux.HandleFunc("PUT "+prefix+"/apps/{app}/source", d.Require(auth.WorkersScriptsEdit, h.putSource))
}

func (h *handlers) getSource(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	dep, files, err := h.d.Deploy.Source(r.PathValue("app"))
	if err != nil {
		h.respondDeploy(w, r, deploy.Result{}, err)
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"deployment": dep.ID, "source": dep.Source, "files": files})
}

// putSource: {"files": {"index.js": {"content": "..."}, "old.js": null},
// "fresh": true to start from an empty project (creating the Worker),
// "source": "editor" | "dashboard"}.
func (h *handlers) putSource(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Files  map[string]*deploy.FileChange `json:"files"`
		Fresh  bool                          `json:"fresh"`
		Source string                        `json:"source"`
		// Runtime places a new Worker (see deploy.Place).
		Runtime string `json:"runtime"`
	}
	// Static uploads come base64-encoded, so allow for the overhead.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, deploy.MaxUpload*4/3+1<<20)).Decode(&req); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "Invalid request body: "+err.Error())
		return
	}
	source := "editor"
	if req.Source == "dashboard" {
		source = "dashboard"
	}
	if req.Fresh {
		if err := h.d.Deploy.Place(r.PathValue("app"), req.Runtime); err != nil {
			h.respondDeploy(w, r, deploy.Result{}, err)
			return
		}
	}
	res, err := h.d.Deploy.DeployFiles(r.Context(), r.PathValue("app"), req.Fresh, req.Files, source)
	h.respondDeploy(w, r, res, err)
}
