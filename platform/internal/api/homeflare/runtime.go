package homeflare

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime/pool"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func registerRuntime(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/apps/{app}/runtime", d.Require(auth.WorkersScriptsRead, h.runtimeInfo))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/convert", d.Require(auth.WorkersScriptsRead, h.convertJob))
}

type classCount struct {
	Class     string `json:"class"`
	Instances int    `json:"instances"`
}

// runtimeInfo describes the app's celld fleet: where it keeps its data, the
// systemd unit, and what `celld diagnose` finds (storage, leases, each node).
func (h *handlers) runtimeInfo(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	name := r.PathValue("app")
	var app store.App
	found := false
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(name); a != nil {
			app, found = *a, true
		}
	})
	if !found {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such app")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	out := map[string]any{
		"runtime":      app.RuntimeName(),
		"bucket":       h.d.Config.AppBucket(name),
		"bucket_scope": map[bool]string{true: "own bucket", false: "shared bucket"}[h.d.Config.BucketPerApp()],
		"unit":         "homeflare-runtime@" + name + ".service",
	}
	if cur, ok := app.Current(); ok {
		out["runtime_version"] = cur.RuntimeVersion
	}
	if st, err := h.d.Runtime.Status(ctx, name); err == nil {
		out["status"] = st
	}
	if app.Runtime == store.PoolRuntime {
		// A pool: its instances' units, its data in the pool's bucket.
		var p store.Pool
		h.d.Store.View(func(st store.State) {
			if x := st.FindPool(app.Pool); x != nil {
				p = *x
			}
		})
		units := []string{}
		for n := 1; n <= p.InstanceCount(); n++ {
			units = append(units, pool.Instance(p.Name, n)+".service")
		}
		out["pool"] = app.Pool
		out["units"] = units
		out["unit"] = strings.Join(units, ", ")
		out["bucket"] = "s3://" + pool.Bucket(p.Name)
		out["bucket_scope"] = "the pool's bucket"
		out["durable_objects"] = durableObjectCounts(ctx, h.d.Runtime, name)
		api.OK(w, http.StatusOK, out)
		return
	}
	if app.RuntimeName() != "celld" {
		// workerd: one process, its data in a volume on this machine.
		delete(out, "bucket")
		delete(out, "bucket_scope")
		if si, ok := h.d.Runtime.(runtime.StateInspector); ok {
			state, err := si.InspectState(ctx, name)
			if err != nil {
				out["state_error"] = err.Error()
			}
			out["state"] = state
		}
		if h.d.Podman != nil {
			if stats, err := h.d.Podman.Stats(ctx); err == nil {
				for _, s := range stats {
					if s.Name == "homeflare-runtime-"+name {
						out["memory_bytes"] = s.MemBytes
					}
				}
			}
		}
		api.OK(w, http.StatusOK, out)
		return
	}
	if dg, ok := h.d.Runtime.(runtime.Diagnoser); ok {
		checks, nodes, err := dg.Diagnose(ctx, name)
		if err != nil {
			out["diagnose_error"] = err.Error()
		}
		out["checks"], out["nodes"] = checks, nodes
	}
	if _, ok := h.d.Runtime.(runtime.Storage); ok {
		out["durable_objects"] = durableObjectCounts(ctx, h.d.Runtime, name)
	}
	api.OK(w, http.StatusOK, out)
}

// durableObjectCounts counts the app's Durable Objects with stored data, by
// class.
func durableObjectCounts(ctx context.Context, rt any, app string) []classCount {
	list := []classCount{}
	s, ok := rt.(runtime.Storage)
	if !ok {
		return list
	}
	counts := map[string]int{}
	if cells, err := s.Cells(ctx, app, 10000); err == nil {
		for _, c := range cells {
			counts[c.Class]++
		}
	}
	for c, n := range counts {
		list = append(list, classCount{c, n})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Class < list[j].Class })
	return list
}
