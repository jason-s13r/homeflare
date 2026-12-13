package homeflare

import (
	"net/http"
	"sort"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/telemetry"
)

// The account home: Homeflare-wide numbers, Worker health and recent
// activity.

func registerOverview(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/overview", d.Require(auth.AnalyticsRead, h.overview))
	mux.HandleFunc("GET "+prefix+"/builds", d.Require(auth.BuildsRead, h.allBuilds))
}

type recentDeployment struct {
	App string `json:"app"`
	store.Deployment
}

type workerCounts struct {
	Total    int `json:"total"`
	Running  int `json:"running"`
	Starting int `json:"starting"`
	Failed   int `json:"failed"`
	Stopped  int `json:"stopped"`
	Archived int `json:"archived"`
	Unknown  int `json:"unknown"`
}

type buildStats struct {
	Count    int     `json:"count"`
	Failed   int     `json:"failed"`
	Minutes  float64 `json:"minutes"`
	Previous float64 `json:"previous_minutes"`
}

// overview: GET /overview?range=1h|24h|7d|… or ?since=&until=
func (h *handlers) overview(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	now := h.d.Now()
	win, err := windowOf(r, now, "24h")
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	key := r.URL.Query().Get("range")
	since, until := win.Since, win.Until
	prevSince := since.Add(-until.Sub(since))

	var apps []store.App
	var counts struct {
		Domains  int `json:"domains"`
		Services int `json:"services"`
		Rules    int `json:"rules"`
		D1       int `json:"d1"`
		R2       int `json:"r2"`
		KV       int `json:"kv"`
		Accounts int `json:"git_accounts"`
	}
	var builds []store.Build
	h.d.Store.View(func(st store.State) {
		apps = st.Apps
		for _, hn := range st.Hostnames {
			if hn.IsService() {
				counts.Services++
			} else {
				counts.Domains++
			}
		}
		counts.Rules, counts.D1, counts.R2, counts.KV, counts.Accounts = len(st.Rules), len(st.D1), len(st.R2), len(st.KV), len(st.GitAccounts)
		builds = append(builds, st.Builds...)
	})

	var workers workerCounts
	var names []string
	var recent []recentDeployment
	for _, a := range apps {
		if _, ok := a.Current(); !ok && a.Git == nil {
			continue // an app record with nothing deployed or connected
		}
		names = append(names, a.Name)
		workers.Total++
		switch {
		case a.Archived:
			workers.Archived++
		case a.Stopped:
			workers.Stopped++
		default:
			st, err := h.d.Runtime.Status(r.Context(), a.Name)
			switch {
			case err != nil || st.State == "unknown":
				workers.Unknown++
			case st.Active:
				workers.Running++
			case st.State == "activating":
				workers.Starting++
			default:
				workers.Failed++
			}
		}
		for _, d := range a.Deployments {
			recent = append(recent, recentDeployment{a.Name, d})
		}
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i].CreatedOn.After(recent[j].CreatedOn) })
	if len(recent) > 6 {
		recent = recent[:6]
	}

	// Build minutes: time spent building, in this range and the one before.
	var bs buildStats
	sort.Slice(builds, func(i, j int) bool { return builds[i].CreatedOn.After(builds[j].CreatedOn) })
	for _, b := range builds {
		if b.StartedOn == nil {
			continue
		}
		end := now
		if b.FinishedOn != nil {
			end = *b.FinishedOn
		}
		mins := end.Sub(*b.StartedOn).Minutes()
		switch {
		case b.StartedOn.After(until):
		case b.StartedOn.After(since):
			bs.Count++
			bs.Minutes += mins
			if b.Status == "failure" {
				bs.Failed++
			}
		case b.StartedOn.After(prevSince):
			bs.Previous += mins
		}
	}
	recentBuilds := builds
	if len(recentBuilds) > 5 {
		recentBuilds = recentBuilds[:5]
	}
	for i := range recentBuilds {
		recentBuilds[i].TokenID = ""
	}

	out := map[string]any{
		"range": key, "workers": workers, "counts": counts, "builds": bs,
		"recent_deployments": nonNil(recent), "recent_builds": nonNil(recentBuilds),
	}
	if h.d.Telemetry != nil {
		m, err := h.d.Telemetry.MetricsRange(names, win.Since, win.Until, win.Step)
		if err != nil {
			api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
			return
		}
		if m.Apps == nil {
			m.Apps = map[string]telemetry.Totals{}
			if len(names) == 1 {
				m.Apps[names[0]] = m.Totals
			}
		}
		out["metrics"] = m
	}
	api.OK(w, http.StatusOK, out)
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// allBuilds lists builds across Workers, newest first: GET /builds?limit=50.
func (h *handlers) allBuilds(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var builds []store.Build
	h.d.Store.View(func(st store.State) { builds = append(builds, st.Builds...) })
	sort.Slice(builds, func(i, j int) bool { return builds[i].CreatedOn.After(builds[j].CreatedOn) })
	if len(builds) > 100 {
		builds = builds[:100]
	}
	for i := range builds {
		builds[i].TokenID = ""
	}
	api.OK(w, http.StatusOK, nonNil(builds))
}
