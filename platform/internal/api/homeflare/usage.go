package homeflare

import (
	"net/http"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/usage"
)

func registerUsage(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/usage", d.Require(auth.WorkersScriptsRead, h.usageReport))
}

// usageReport: GET /usage[?month=2006-01] — the month's usage of each pool
// (a Cloudflare account) against Cloudflare's tiers. Workers outside pools
// make one group, "homeflare" (Homeflare's own account), their requests
// counted from logs.
func (h *handlers) usageReport(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.d.Usage == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "usage isn't kept on this platform")
		return
	}
	now := h.d.Now().UTC()
	month := r.URL.Query().Get("month")
	if month == "" {
		month = usage.Month(now)
	}
	if !usage.ValidMonth(month) {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "month is YYYY-MM")
		return
	}
	asOf := now
	if month != usage.Month(now) {
		t, _ := time.Parse("2006-01", month)
		asOf = t.AddDate(0, 1, 0).Add(-time.Second) // a past month: all of it
	}

	groups := map[string][]string{}
	var outside []string
	h.d.Store.View(func(st store.State) {
		for _, p := range st.Pools {
			groups[p.Name] = []string{}
		}
		for _, a := range st.Apps {
			if a.Archived {
				continue
			}
			if a.Runtime == store.PoolRuntime && a.Pool != "" {
				groups[a.Pool] = append(groups[a.Pool], a.Name)
			} else {
				outside = append(outside, a.Name)
			}
		}
	})
	if h.d.Pools != nil && month == usage.Month(now) {
		for p := range groups {
			h.d.Pools.FlushMeters(r.Context(), p)
		}
	}
	days, err := h.d.Usage.Days(month)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if len(outside) > 0 {
		// Each celld Worker is a pool of its own, named after it.
		for _, app := range outside {
			groups[app] = []string{app}
		}
		if h.d.Telemetry != nil {
			start, _ := time.Parse("2006-01", month)
			for _, app := range outside {
				byDay, err := h.d.Telemetry.RequestsByDay(app, start.UnixMilli(), start.AddDate(0, 1, 0).UnixMilli())
				if err != nil {
					continue
				}
				for day, n := range byDay {
					if days[day] == nil {
						days[day] = map[string]usage.Counts{}
					}
					if days[day][app] == nil {
						days[day][app] = usage.Counts{}
					}
					days[day][app]["requests"] += float64(n)
				}
			}
		}
	}
	api.OK(w, http.StatusOK, usage.Build(groups, days, asOf))
}
