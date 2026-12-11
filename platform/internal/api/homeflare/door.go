package homeflare

import (
	"net/http"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// maxDoorImport guards against a runaway upload; it isn't a size an object
// may have.
const maxDoorImport = 4 << 30

func registerDoor(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/apps/{app}/durable-objects/{class}/export", d.Require(auth.WorkersScriptsRead, h.door))
	mux.HandleFunc("POST "+prefix+"/apps/{app}/durable-objects/{class}/import", d.Require(auth.WorkersScriptsEdit, h.door))
}

// door exports or imports one Durable Object (?name= as idFromName takes it,
// or ?id=) of an app in a pool: its SQL tables, its key-value storage and
// its alarm, as JSON. An import replaces everything the object held.
func (h *handlers) door(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.d.Pools == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeInvalidRequest, "This Homeflare has no workerd pools")
		return
	}
	app, class := r.PathValue("app"), r.PathValue("class")
	name, id := r.URL.Query().Get("name"), r.URL.Query().Get("id")
	if (name == "") == (id == "") {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "Name the object with ?name= or ?id=")
		return
	}
	var pool string
	found := false
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			found = true
			if a.Runtime == store.PoolRuntime {
				pool = a.Pool
			}
		}
	})
	if !found {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "No Worker "+app)
		return
	}
	if pool == "" {
		api.Fail(w, http.StatusConflict, api.CodeInvalidRequest, "Durable Objects import and export only in a pool: move "+app+" to one first")
		return
	}
	op := "export"
	if r.Method == http.MethodPost {
		op = "import"
	}
	status, body, err := h.d.Pools.Door(r.Context(), pool, app, class, op, name, id, http.MaxBytesReader(w, r.Body, maxDoorImport))
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
