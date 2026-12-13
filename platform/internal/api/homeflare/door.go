package homeflare

import (
	"net/http"
	"path"
	"strconv"
	"time"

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
	// The Dashboard's data browser: one object's key-value storage, and SQL
	// run inside it.
	mux.HandleFunc("GET "+prefix+"/apps/{app}/durable-objects/{class}/kv", d.Require(auth.WorkersScriptsRead, h.door))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/durable-objects/{class}/counts", d.Require(auth.WorkersScriptsRead, h.door))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/durable-objects/{class}/invocations", d.Require(auth.WorkersScriptsRead, h.cellStats))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/durable-objects-invocations", d.Require(auth.WorkersScriptsRead, h.classStats))
	mux.HandleFunc("POST "+prefix+"/apps/{app}/durable-objects/{class}/query", d.Require(auth.WorkersScriptsEdit, h.door))
}

// door exports or imports one Durable Object (?name= as idFromName takes it,
// or ?id=) of an app in a pool: its SQL tables, its key-value storage and
// its alarm, as JSON. An import replaces everything the object held.
func (h *handlers) door(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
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
	op := path.Base(r.URL.Path)
	extra := map[string]string{}
	for _, k := range []string{"prefix", "start", "limit"} {
		if v := r.URL.Query().Get(k); v != "" {
			extra[k] = v
		}
	}
	body := http.MaxBytesReader(w, r.Body, maxDoorImport)
	var (
		status int
		out    []byte
		err    error
	)
	switch {
	case pool != "" && h.d.Pools != nil:
		status, out, err = h.d.Pools.Door(r.Context(), pool, app, class, op, name, id, body, extra)
	case pool == "" && h.d.CelldDoor != nil:
		status, out, err = h.d.CelldDoor.Door(r.Context(), app, class, op, name, id, body, extra)
	default:
		api.Fail(w, http.StatusNotImplemented, api.CodeInvalidRequest, "This Homeflare can't reach "+app+"'s Durable Objects")
		return
	}
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(out)
}

// cellStats is each of a class's objects' invocations in the last ?hours=
// (24 by default), busiest first: the Durable Object page's instances.
func (h *handlers) cellStats(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	since, until, ok := doWindow(w, r, h.d.Now())
	if !ok {
		return
	}
	cells, err := h.d.Telemetry.Cells(r.PathValue("app"), r.PathValue("class"), since, until)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, cells)
}

// classStats is each of an app's Durable Object classes' invocations in the
// last ?hours= (24 by default).
func (h *handlers) classStats(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	since, until, ok := doWindow(w, r, h.d.Now())
	if !ok {
		return
	}
	out, err := h.d.Telemetry.Classes(r.PathValue("app"), since, until)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, out)
}

// doWindow is a Durable Object stats request's window, in unix
// milliseconds: ?hours= (the last that many), or a window (?range=, or
// ?since=&until=); the last 24 hours without either.
func doWindow(w http.ResponseWriter, r *http.Request, now time.Time) (since, until int64, ok bool) {
	if v := r.URL.Query().Get("hours"); v != "" {
		hours, _ := strconv.Atoi(v)
		if hours <= 0 || hours > 24*366 {
			hours = 24
		}
		return now.UnixMilli() - int64(hours)*3600_000, now.UnixMilli(), true
	}
	win, err := windowOf(r, now, "24h")
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return 0, 0, false
	}
	return win.Since.UnixMilli(), win.Until.UnixMilli(), true
}
