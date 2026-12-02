package homeflare

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Worker variables. They're app settings like secrets: set here (or by a
// Wrangler deploy's vars, kept with keep_vars), and applied to every
// deployment, so a change redeploys the current build.
func registerVars(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/apps/{app}/vars", d.Require(auth.WorkersScriptsRead, h.listVars))
	mux.HandleFunc("PUT "+prefix+"/apps/{app}/vars/{name}", d.Require(auth.WorkersScriptsEdit, h.putVar))
	mux.HandleFunc("DELETE "+prefix+"/apps/{app}/vars/{name}", d.Require(auth.WorkersScriptsEdit, h.deleteVar))
}

func (h *handlers) listVars(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	out := []deploy.VarInfo{}
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(r.PathValue("app")); a != nil {
			out = deploy.ListVars(*a)
		}
	})
	api.OK(w, http.StatusOK, out)
}

type putVarRequest struct {
	Type  string          `json:"type"`  // plain_text (default) | json
	Value json.RawMessage `json:"value"` // a string for plain_text; any JSON for json
}

func (h *handlers) putVar(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req putVarRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	v := store.Var{Type: req.Type}
	if v.Type == "" {
		v.Type = "plain_text"
	}
	if v.Type == "plain_text" {
		if err := json.Unmarshal(req.Value, &v.Text); err != nil {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "a plain_text variable's value must be a string")
			return
		}
	} else {
		v.JSON = req.Value
	}
	res, err := h.d.Deploy.PutVar(r.Context(), r.PathValue("app"), r.PathValue("name"), v)
	h.respondSettings(w, res, err)
}

func (h *handlers) deleteVar(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	res, err := h.d.Deploy.DeleteVar(r.Context(), r.PathValue("app"), r.PathValue("name"))
	h.respondSettings(w, res, err)
}

// respondSettings answers a settings change; code 10102 says it redeployed.
func (h *handlers) respondSettings(w http.ResponseWriter, res *deploy.Result, err error) {
	var ue deploy.UserError
	switch {
	case errors.Is(err, deploy.ErrNotFound):
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	case errors.As(err, &ue):
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	case err != nil:
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	var msgs []api.Message
	if res != nil {
		msgs = append(msgs, api.Message{Code: 10102, Message: "redeployed as " + res.Deployment.ID})
		if res.StartErr != nil {
			msgs = append(msgs, api.Message{Code: 10100, Message: "starting the runtime failed: " + res.StartErr.Error()})
		}
	}
	api.OK(w, http.StatusOK, map[string]any{}, msgs...)
}
