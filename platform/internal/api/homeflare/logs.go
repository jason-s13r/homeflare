package homeflare

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/telemetry"
)

func registerLogs(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/apps/{app}/logs", d.Require(auth.WorkersTailRead, h.queryLogs))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/logs/live", d.Require(auth.WorkersTailRead, h.liveLogs))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/metrics", d.Require(auth.AnalyticsRead, h.metrics))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/logs/stats", d.Require(auth.WorkersTailRead, h.logStats))
	mux.HandleFunc("GET "+prefix+"/logs/stats", d.Require(auth.WorkersTailRead, h.logStats))
	mux.HandleFunc("GET "+prefix+"/services/{name}/logs/stats", d.Require(auth.WorkersTailRead, h.logStats))
	// Across Workers: every app, or ?apps=a,b.
	mux.HandleFunc("GET "+prefix+"/logs", d.Require(auth.WorkersTailRead, h.queryLogs))
	mux.HandleFunc("GET "+prefix+"/logs/live", d.Require(auth.WorkersTailRead, h.liveLogs))
	mux.HandleFunc("GET "+prefix+"/metrics", d.Require(auth.AnalyticsRead, h.metrics))
	// A Service's access logs, from Caddy.
	mux.HandleFunc("GET "+prefix+"/services/{name}/logs", d.Require(auth.WorkersTailRead, h.queryLogs))
	mux.HandleFunc("GET "+prefix+"/services/{name}/logs/live", d.Require(auth.WorkersTailRead, h.liveLogs))
	mux.HandleFunc("GET "+prefix+"/services/{name}/metrics", d.Require(auth.AnalyticsRead, h.metrics))
	// Any measure over time, split by a field, against an earlier period.
	mux.HandleFunc("GET "+prefix+"/apps/{app}/metrics/series", d.Require(auth.AnalyticsRead, h.series))
	mux.HandleFunc("GET "+prefix+"/metrics/series", d.Require(auth.AnalyticsRead, h.series))
	mux.HandleFunc("GET "+prefix+"/services/{name}/metrics/series", d.Require(auth.AnalyticsRead, h.series))
}

// series: GET .../metrics/series?measure=&group=&top=&compare=1d|7d|previous
// &range= or since=&until=, and the Logs filters (q, status, method, where…).
func (h *handlers) series(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	apps, ok := h.logsApps(w, r)
	if !ok {
		return
	}
	win, err := windowOf(r, h.d.Now(), "24h")
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	q := r.URL.Query()
	top, _ := strconv.Atoi(q.Get("top"))
	sq := telemetry.SeriesQuery{
		Apps: apps, Filter: logFilter(r), From: win.Since, To: win.Until, Step: win.Step,
		Measure: q.Get("measure"), GroupBy: q.Get("group"), Top: min(max(top, 0), 10),
	}
	if sq.Measure == "" {
		sq.Measure = "requests"
	}
	switch c := q.Get("compare"); c {
	case "":
	case "previous":
		sq.Compare = win.Until.Sub(win.Since)
	default:
		d, ok := parseRange(c)
		if !ok || d > 366*24*time.Hour {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "compare must be previous, or a duration such as 1d or 7d")
			return
		}
		sq.Compare = d
	}
	s, err := h.d.Telemetry.Series(sq)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, s)
}

// logsApps is the apps a request covers: the {app} in its path, or every
// app (narrowed by ?apps=a,b) on the Homeflare-wide routes.
func (h *handlers) logsApps(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	if r.PathValue("app") != "" {
		app, ok := h.logsApp(w, r)
		return []string{app}, ok
	}
	if h.d.Telemetry == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "logs aren't configured on this platform")
		return nil, false
	}
	if name := strings.ToLower(r.PathValue("name")); name != "" {
		found := false
		h.d.Store.View(func(st store.State) {
			h := st.FindHostname(name)
			found = h != nil && h.IsService()
		})
		if !found {
			api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such service")
			return nil, false
		}
		return []string{telemetry.ServicePrefix + name}, true
	}
	want := map[string]bool{}
	for _, a := range strings.Split(r.URL.Query().Get("apps"), ",") {
		if a = strings.TrimSpace(a); a != "" {
			want[a] = true
		}
	}
	// Every Worker and every Service (its Caddy access log, as "@<host>"):
	// ?apps= narrows to some, by Worker name or "@<host>".
	var out []string
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			if len(want) == 0 || want[a.Name] {
				out = append(out, a.Name)
			}
		}
		for _, hn := range st.Hostnames {
			if n := telemetry.ServicePrefix + hn.Name; hn.IsService() && (len(want) == 0 || want[n]) {
				out = append(out, n)
			}
		}
	})
	return out, true
}

// logFilter reads ?q=&outcome=a,b&level=a,b&type=a,b&method=GET&status=4xx,500&min_ms=100.
func logFilter(r *http.Request) telemetry.Filter {
	q := r.URL.Query()
	list := func(k string) []string {
		var out []string
		for _, v := range strings.Split(q.Get(k), ",") {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	f := telemetry.Filter{
		Query: q.Get("q"), Outcomes: list("outcome"), Levels: list("level"), Types: list("type"), Methods: list("method"),
		Issue: q.Get("issue"),
	}
	f.Since, _ = strconv.ParseInt(q.Get("since"), 10, 64)
	f.Statuses = list("status")
	f.MinMs, _ = strconv.ParseFloat(q.Get("min_ms"), 64)
	// where=field=value, or where=field!=value; repeated.
	for _, w := range q["where"] {
		field, value, ok := strings.Cut(w, "=")
		if !ok || field == "" {
			continue
		}
		not := strings.HasSuffix(field, "!")
		f.Where = append(f.Where, telemetry.Where{Field: strings.TrimSuffix(field, "!"), Value: value, Not: not})
	}
	return f
}

// logStats: GET .../logs/stats?since=&until=&group=<field>&<filters>: the
// matching events' histogram and counts by field.
func (h *handlers) logStats(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	apps, ok := h.logsApps(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	until, _ := strconv.ParseInt(q.Get("until"), 10, 64)
	if until <= 0 {
		until = time.Now().UnixMilli() + 1
	}
	f := logFilter(r)
	since := f.Since
	if since <= 0 {
		since = until - 24*time.Hour.Milliseconds()
	}
	group := q.Get("group")
	if group != "" && !slices.Contains(telemetry.GroupFields, group) {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "group must be one of "+strings.Join(telemetry.GroupFields, ", "))
		return
	}
	st, err := h.d.Telemetry.Stats(apps, f, since, until, group)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, st)
}

func (h *handlers) logsApp(w http.ResponseWriter, r *http.Request) (string, bool) {
	if h.d.Telemetry == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "logs aren't configured on this platform")
		return "", false
	}
	name := r.PathValue("app")
	found := false
	h.d.Store.View(func(st store.State) { found = st.FindApp(name) != nil })
	if !found {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such app")
		return "", false
	}
	return name, true
}

// queryLogs lists stored events, newest first. Page with ?before=<timestamp of
// the last event>.
func (h *handlers) queryLogs(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	apps, ok := h.logsApps(w, r)
	if !ok {
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	events, err := h.d.Telemetry.QuerySorted(apps, logFilter(r), before, r.URL.Query().Get("sort"), offset, limit)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, events)
}

// liveLogs streams new events as Server-Sent Events, one JSON event each.
func (h *handlers) liveLogs(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	apps, ok := h.logsApps(w, r)
	if !ok {
		return
	}
	// One Worker or Service streams just its events; Homeflare-wide streams
	// the Workers' (narrowed by ?apps=).
	app, only := "", map[string]bool{}
	if r.PathValue("app") != "" || r.PathValue("name") != "" {
		app = apps[0]
	} else {
		for _, a := range apps {
			only[a] = true
		}
		if len(only) == 0 {
			only[" none"] = true
		}
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": connected\n\n")
	_ = rc.Flush()

	events, cancel := h.d.Telemetry.Subscribe(app, logFilter(r))
	defer cancel()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			if len(only) > 0 && !only[ev.App] {
				continue
			}
			b, _ := json.Marshal(ev)
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return
			}
			_ = rc.Flush()
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}

// metrics: GET /apps/{app}/metrics?range=1h|24h|7d|… or ?since=&until=
func (h *handlers) metrics(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	apps, ok := h.logsApps(w, r)
	if !ok {
		return
	}
	win, err := windowOf(r, h.d.Now(), "24h")
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	m, err := h.d.Telemetry.MetricsRange(apps, win.Since, win.Until, win.Step)
	if r.PathValue("app") == "" && r.PathValue("name") == "" && m.Apps == nil {
		m.Apps = map[string]telemetry.Totals{}
		for _, a := range apps { // one app: its totals are the breakdown
			m.Apps[a] = m.Totals
		}
	}
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, m)
}
