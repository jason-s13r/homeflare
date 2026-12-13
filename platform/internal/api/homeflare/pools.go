package homeflare

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime/pool"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func registerPools(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/pools", d.Require(auth.PoolsRead, h.listPools))
	mux.HandleFunc("POST "+prefix+"/pools", d.Require(auth.PoolsEdit, h.createPool))
	mux.HandleFunc("DELETE "+prefix+"/pools/{pool}", d.Require(auth.PoolsEdit, h.deletePool))
}

// deletePool: DELETE /pools/{name or id}, only an empty pool.
func (h *handlers) deletePool(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	err := h.d.Deploy.DeletePool(r.Context(), r.PathValue("pool"))
	var ue deploy.UserError
	switch {
	case errors.Is(err, deploy.ErrNotFound):
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
	case errors.As(err, &ue):
		api.Fail(w, http.StatusConflict, api.CodeConflict, err.Error())
	case err != nil:
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
	default:
		api.OK(w, http.StatusOK, map[string]any{"name": r.PathValue("pool")})
	}
}

// poolView is a pool (a Cloudflare account) and what's in it.
type poolView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Runtime   string    `json:"runtime"`
	Instances int       `json:"instances"`
	CreatedOn time.Time `json:"created_on"`
	Apps      []string  `json:"apps"`
	D1        []string  `json:"d1"`
	KV        []string  `json:"kv"`
	R2        []string  `json:"r2"`
	// Running is how many of its instances run (when the runtime says).
	Running *int `json:"running,omitempty"`
	// Worker is set for a pool of one: a Worker outside a workerd pool (its
	// own celld fleet, or its own workerd process), which the pool is named
	// after. Runtime says which.
	Worker string `json:"worker,omitempty"`
	// Units are a workerd pool's instances' systemd units, and Bucket where
	// its data is kept.
	Units  []string `json:"units,omitempty"`
	Bucket string   `json:"bucket,omitempty"`
}

func (h *handlers) listPools(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	out := []poolView{}
	h.d.Store.View(func(st store.State) {
		for _, p := range st.Pools {
			v := poolView{ID: p.ID, Name: p.Name, Runtime: p.Runtime, Instances: p.InstanceCount(), CreatedOn: p.CreatedOn,
				Apps: []string{}, D1: []string{}, KV: []string{}, R2: []string{}, Bucket: "s3://" + pool.Bucket(p.Name)}
			for n := 1; n <= p.InstanceCount(); n++ {
				v.Units = append(v.Units, pool.Instance(p.Name, n)+".service")
			}
			for _, a := range st.PoolApps(p.Name) {
				if a.Runtime == store.PoolRuntime {
					v.Apps = append(v.Apps, a.Name)
				}
			}
			for _, d := range st.D1 {
				if d.Pool == p.Name {
					v.D1 = append(v.D1, d.Name)
				}
			}
			for _, n := range st.KV {
				if n.Pool == p.Name {
					v.KV = append(v.KV, n.Title)
				}
			}
			for _, b := range st.R2 {
				if b.Pool == p.Name {
					v.R2 = append(v.R2, b.Name)
				}
			}
			out = append(out, v)
		}
		for _, a := range st.Apps {
			if a.Runtime == store.PoolRuntime {
				continue
			}
			v := poolView{ID: store.FleetAccountID(a.Name), Name: a.Name, Runtime: a.RuntimeName(), Instances: 1, CreatedOn: a.CreatedOn,
				Worker: a.Name, Apps: []string{a.Name}, D1: []string{}, KV: []string{}, R2: []string{}}
			for _, d := range st.D1 {
				if d.App == a.Name {
					v.D1 = append(v.D1, d.Name)
				}
			}
			for _, n := range st.KV {
				if n.App == a.Name {
					v.KV = append(v.KV, n.Title)
				}
			}
			for _, b := range st.R2 {
				if b.App == a.Name {
					v.R2 = append(v.R2, b.Name)
				}
			}
			out = append(out, v)
		}
	})
	if ps, ok := h.d.Deploy.Pools.(interface {
		PoolState(ctx context.Context, pool string) (active, total int)
	}); ok {
		for i := range out {
			if out[i].Worker != "" {
				continue
			}
			active, _ := ps.PoolState(r.Context(), out[i].Name)
			out[i].Running = &active
		}
	}
	api.OK(w, http.StatusOK, out)
}

// createPool: POST /pools {"name": "shop"} — a workerd pool, empty until a
// Worker is moved or deployed into it.
func (h *handlers) createPool(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Name string `json:"name"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if err := h.d.Deploy.EnsurePoolRecord(req.Name); err != nil {
		status := http.StatusInternalServerError
		if _, ok := err.(deploy.UserError); ok {
			status = http.StatusBadRequest
		}
		api.Fail(w, status, api.CodeInvalidRequest, err.Error())
		return
	}
	var v *store.Pool
	h.d.Store.View(func(st store.State) {
		if p := st.FindPool(req.Name); p != nil {
			cp := *p
			v = &cp
		}
	})
	api.OK(w, http.StatusOK, v)
}
