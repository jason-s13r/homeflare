package homeflare

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
	"github.com/jason-s13r/homeflare/platform/internal/resources"
)

// sourcedLine is a line of some process's output.
type sourcedLine struct {
	podman.LogLine
	Kind string `json:"kind"` // container | unit
	Name string `json:"name"`
}

// allProcessLogs: GET /processes/logs?since=&until=&q=&limit= — every
// container's and user service's output in a window, merged newest first.
// Each process gives at most limit lines, so a chatty one can't hide the rest
// for long; the merged list is cut to limit.
func (h *handlers) allProcessLogs(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 300
	}
	now := time.Now()
	since, until := now.Add(-time.Hour), now
	if ms, err := strconv.ParseInt(q.Get("since"), 10, 64); err == nil && ms > 0 {
		since = time.UnixMilli(ms)
	}
	if ms, err := strconv.ParseInt(q.Get("until"), 10, 64); err == nil && ms > 0 {
		until = time.UnixMilli(ms)
	}
	text := strings.ToLower(q.Get("q"))
	only := map[string]bool{}
	for _, k := range strings.Split(q.Get("processes"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			only[k] = true
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	type proc struct{ kind, name string }
	var procs []proc
	if h.d.Podman != nil {
		if cs, err := h.d.Podman.Containers(ctx); err == nil {
			for _, c := range cs {
				procs = append(procs, proc{resources.Container, c.Name})
			}
		}
	}
	if us, err := systemdbus.UserServices(ctx); err == nil {
		for _, u := range us {
			procs = append(procs, proc{resources.Unit, u.Unit})
		}
	}
	var (
		mu  sync.Mutex
		out []sourcedLine
		wg  sync.WaitGroup
		sem = make(chan struct{}, 6)
	)
	for _, p := range procs {
		if len(only) > 0 && !only[p.kind+":"+p.name] {
			continue
		}
		wg.Add(1)
		go func(p proc) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var lines []sourcedLine
			add := func(l podman.LogLine) {
				if l.Time > until.UnixMilli() || (text != "" && !strings.Contains(strings.ToLower(l.Text), text)) {
					return
				}
				lines = append(lines, sourcedLine{l, p.kind, p.name})
			}
			if p.kind == resources.Container {
				_ = h.d.Podman.Logs(ctx, p.name, podman.LogOptions{Tail: limit, Since: since, Until: until}, add)
			} else {
				_ = systemdbus.Journal(ctx, p.name, limit, since, false, add)
			}
			if len(lines) > limit {
				lines = lines[len(lines)-limit:]
			}
			mu.Lock()
			out = append(out, lines...)
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []sourcedLine{}
	}
	api.OK(w, http.StatusOK, out)
}
