package homeflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/appmetrics"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
	"github.com/jason-s13r/homeflare/platform/internal/resources"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Processes: the containers and user service units on this machine, with
// their output (Podman's logs, the unit's journal) and resource use.

func registerProcesses(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/processes", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.listProcesses))
	mux.HandleFunc("GET "+prefix+"/processes/logs", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.allProcessLogs))
	mux.HandleFunc("GET "+prefix+"/processes/{kind}/{name}/logs", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.processLogs))
	mux.HandleFunc("GET "+prefix+"/processes/{kind}/{name}/logs/live", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.processLiveLogs))
	mux.HandleFunc("GET "+prefix+"/processes/{kind}/{name}/resources", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.processResources))
	mux.HandleFunc("GET "+prefix+"/processes/{kind}/{name}/inspect", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.processInspect))
	mux.HandleFunc("GET "+prefix+"/disk-usage", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.diskUsage))
	mux.HandleFunc("GET "+prefix+"/processes/{kind}/{name}/app-metrics", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.processAppMetrics))
	mux.HandleFunc("PUT "+prefix+"/processes/{kind}/{name}/app-metrics", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.setProcessAppMetrics))
	mux.HandleFunc("GET "+prefix+"/services/{name}/process", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.serviceProcessGet))
}

// serviceProcessGet says what runs a service: {"key", "kind", "name", "auto"},
// or a null result when Homeflare can't tell.
func (h *handlers) serviceProcessGet(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	name := strings.ToLower(r.PathValue("name"))
	var svc *store.Hostname
	h.d.Store.View(func(st store.State) {
		if x := st.FindHostname(name); x != nil && x.IsService() {
			c := *x
			svc = &c
		}
	})
	if svc == nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such service")
		return
	}
	var containers []podman.Container
	if h.d.Podman != nil && svc.Process == "" {
		containers, _ = h.d.Podman.Containers(r.Context())
	}
	key := serviceProcess(*svc, containers)
	if key == "" {
		api.OK(w, http.StatusOK, nil)
		return
	}
	kind, pname, _ := strings.Cut(key, ":")
	api.OK(w, http.StatusOK, map[string]any{"key": key, "kind": kind, "name": pname, "auto": svc.Process == ""})
}

type processInfo struct {
	Key         string   `json:"key"`
	Kind        string   `json:"kind"` // container | unit
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Image       string   `json:"image,omitempty"`
	State       string   `json:"state"`
	Pod         string   `json:"pod,omitempty"`
	Unit        string   `json:"unit,omitempty"`
	Homeflare   bool     `json:"homeflare,omitempty"` // one of Homeflare's own
	Worker      string   `json:"worker,omitempty"`    // a Worker's runtime
	Services    []string `json:"services"`            // service hostnames it runs
	Networks    []string `json:"networks,omitempty"`  // a container's (its pod's, in a pod)
	App         string   `json:"app,omitempty"`       // its Quadlet application (the folder its file is in)
	Quadlet     string   `json:"quadlet,omitempty"`   // its Quadlet file, e.g. money-app.container
	// Controllable: the user's own, so the Dashboard can start, stop,
	// restart and pull it (Homeflare's own containers have their own controls).
	Controllable bool `json:"controllable,omitempty"`
	// NewerImage: its tag names a newer local image than the one it runs
	// (pulled since it started): a restart (Quadlet) or recreate uses it.
	NewerImage bool              `json:"newer_image,omitempty"`
	Sample     *resources.Sample `json:"sample,omitempty"`
}

const runtimePrefix = "homeflare-runtime-"

func (h *handlers) listProcesses(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	out := map[string]any{}
	errs := map[string]string{}
	var latest map[string]resources.Sample
	if h.d.Resources != nil {
		latest = h.d.Resources.Latest()
		for k, v := range h.d.Resources.Errors() {
			errs[k] = v
		}
	}
	sample := func(key string) *resources.Sample {
		if s, ok := latest[key]; ok {
			return &s
		}
		return nil
	}

	var containers []podman.Container
	if h.d.Podman == nil {
		errs[resources.Container] = "Homeflare can't see Podman: run install.sh again to give the platform the Podman socket (podman.socket)."
	} else if list, err := h.d.Podman.Containers(r.Context()); err != nil {
		errs[resources.Container] = err.Error()
	} else {
		containers = list
	}
	services := h.serviceProcesses(containers)
	// Quadlet files by the unit they make: what application each process
	// belongs to, and the volumes, networks and stopped units that belong
	// with it.
	quadlets := map[string]podman.Quadlet{}
	if h.d.Podman != nil {
		if list, err := h.d.Podman.Quadlets(r.Context()); err == nil {
			for _, q := range list {
				quadlets[q.Unit] = q
			}
			out["quadlets"] = list
		}
	}
	fromQuadlet := func(p *processInfo, unit string) {
		if q, ok := quadlets[unit]; ok {
			p.App, p.Quadlet = q.App, q.Name
		}
	}

	var images map[string]string
	if h.d.Podman != nil && len(containers) > 0 {
		images, _ = h.d.Podman.ImageIDs(r.Context())
	}
	procs := []processInfo{}
	for _, c := range containers {
		p := processInfo{Key: resources.Key(resources.Container, c.Name), Kind: resources.Container, Name: c.Name,
			Image: c.Image, State: c.State, Pod: c.Pod, Unit: c.Unit, Services: []string{}, Networks: c.Networks}
		p.Homeflare = strings.HasPrefix(c.Name, "homeflare-") || c.Pod == "homeflare"
		p.Controllable = !ownedByHomeflare(c)
		if id, ok := images[c.Image]; ok && c.ImageID != "" && id != c.ImageID {
			p.NewerImage = true
		}
		if app, ok := strings.CutPrefix(c.Name, runtimePrefix); ok {
			p.Worker = app
		}
		p.Services = append(p.Services, services[p.Key]...)
		p.Sample = sample(p.Key)
		fromQuadlet(&p, c.Unit)
		procs = append(procs, p)
	}
	if units, err := systemdbus.UserServices(r.Context()); err != nil {
		errs[resources.Unit] = err.Error()
	} else {
		for _, u := range units {
			p := processInfo{Key: resources.Key(resources.Unit, u.Unit), Kind: resources.Unit, Name: u.Unit,
				Description: u.Description, State: u.ActiveState, Services: []string{}, Controllable: true}
			p.Services = append(p.Services, services[p.Key]...)
			p.Sample = sample(p.Key)
			fromQuadlet(&p, u.Unit)
			procs = append(procs, p)
		}
	}
	out["processes"] = procs
	host := map[string]any{"sample": sample(resources.Host)}
	if h.d.Podman != nil {
		if info, err := h.d.Podman.Host(r.Context()); err == nil {
			info.MemAvailable = memAvailable()
			host["info"] = info
		}
	}
	out["host"] = host
	out["errors"] = errs
	out["sampling"] = h.d.Resources != nil
	api.OK(w, http.StatusOK, out)
}

// serviceProcesses maps process keys to the service hostnames they run: a
// service's own Process, else its upstream's container (by name, by pod
// name, or by published port on host.containers.internal).
func (h *handlers) serviceProcesses(containers []podman.Container) map[string][]string {
	out := map[string][]string{}
	if h.d.Edge == nil {
		return out
	}
	for _, s := range h.d.Edge.Services() {
		if key := serviceProcess(s, containers); key != "" {
			out[key] = append(out[key], s.Name)
		}
	}
	return out
}

func serviceProcess(s store.Hostname, containers []podman.Container) string {
	if s.Process != "" {
		return s.Process
	}
	host, portStr, err := net.SplitHostPort(s.Upstream)
	if err != nil {
		return ""
	}
	port, _ := strconv.Atoi(portStr)
	var byPod string
	for _, c := range containers {
		switch {
		case host == "host.containers.internal":
			for _, p := range c.Ports {
				// Pod members all show the pod's ports: take the one
				// whose own port it is, or the first member.
				if p.Host == port && (!c.PodPorts || byPod == "") {
					if !c.PodPorts {
						return resources.Key(resources.Container, c.Name)
					}
					byPod = c.Name
				}
			}
		case host == c.Name:
			return resources.Key(resources.Container, c.Name)
		case host == c.Pod && byPod == "":
			byPod = c.Name
		}
	}
	if byPod != "" {
		return resources.Key(resources.Container, byPod)
	}
	return ""
}

// process reads {kind}/{name}; ok is false after writing an error.
func (h *handlers) process(w http.ResponseWriter, r *http.Request) (kind, name string, ok bool) {
	kind, name = r.PathValue("kind"), r.PathValue("name")
	switch kind {
	case resources.Container:
		if h.d.Podman == nil {
			api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "Homeflare can't see Podman: run install.sh again to give the platform the Podman socket")
			return "", "", false
		}
	case resources.Unit:
		if !strings.HasSuffix(name, ".service") {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "not a service unit")
			return "", "", false
		}
	case resources.Host:
	default:
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such kind of process")
		return "", "", false
	}
	return kind, name, true
}

// processLogs: GET .../logs?tail=200&since=<unix ms>&until=<unix ms>, oldest first.
func (h *handlers) processLogs(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	kind, name, ok := h.process(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	tail, _ := strconv.Atoi(q.Get("tail"))
	if tail <= 0 || tail > 5000 {
		tail = 300
	}
	var since, until time.Time
	if ms, err := strconv.ParseInt(q.Get("since"), 10, 64); err == nil && ms > 0 {
		since = time.UnixMilli(ms)
	}
	if ms, err := strconv.ParseInt(q.Get("until"), 10, 64); err == nil && ms > 0 {
		until = time.UnixMilli(ms)
	}
	lines := []podman.LogLine{}
	add := func(l podman.LogLine) { lines = append(lines, l) }
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var err error
	switch kind {
	case resources.Container:
		err = h.d.Podman.Logs(ctx, name, podman.LogOptions{Tail: tail, Since: since, Until: until}, add)
	case resources.Unit:
		err = systemdbus.Journal(ctx, name, tail, since, false, add)
	default:
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "the machine has no logs here")
		return
	}
	if errors.Is(err, podman.ErrNotFound) {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such container")
		return
	}
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	if !until.IsZero() {
		cut := until.UnixMilli()
		kept := lines[:0]
		for _, l := range lines {
			if l.Time <= cut {
				kept = append(kept, l)
			}
		}
		lines = kept
	}
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	api.OK(w, http.StatusOK, lines)
}

// processLiveLogs streams new lines as Server-Sent Events.
func (h *handlers) processLiveLogs(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	kind, name, ok := h.process(w, r)
	if !ok || kind == resources.Host {
		if ok {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "the machine has no logs here")
		}
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": connected\n\n")
	_ = rc.Flush()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	lines := make(chan podman.LogLine, 256)
	done := make(chan error, 1)
	go func() {
		send := func(l podman.LogLine) {
			select {
			case lines <- l:
			case <-ctx.Done():
			}
		}
		var err error
		if kind == resources.Container {
			err = h.d.Podman.Logs(ctx, name, podman.LogOptions{Follow: true}, send)
		} else {
			err = systemdbus.Journal(ctx, name, 0, time.Time{}, true, send)
		}
		done <- err
	}()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case err := <-done:
			msg := "ended"
			if err != nil && ctx.Err() == nil {
				msg = err.Error()
			}
			b, _ := json.Marshal(map[string]string{"message": msg})
			fmt.Fprintf(w, "event: end\ndata: %s\n\n", b)
			_ = rc.Flush()
			return
		case l := <-lines:
			b, _ := json.Marshal(l)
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

// processResources: GET .../resources?range=15m|1h|24h|7d|… or ?since=&until=
func (h *handlers) processResources(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	kind, name, ok := h.process(w, r)
	if !ok {
		return
	}
	if h.d.Resources == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "resource sampling is off on this platform")
		return
	}
	win, err := windowOf(r, h.d.Now(), "1h")
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	// Samples are every 10 seconds: finer than that is empty buckets.
	step := max(stepFor(win.Until.Sub(win.Since), 120), 10*time.Second)
	until, since := win.Until.UnixMilli(), win.Since.UnixMilli()
	samples, err := h.d.Resources.Query(resources.Key(kind, name), since, until, step.Milliseconds())
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].T < samples[j].T })
	api.OK(w, http.StatusOK, map[string]any{"since": since, "until": until, "step_ms": step.Milliseconds(), "samples": samples})
}

// processAppMetrics: GET /processes/{kind}/{name}/app-metrics: the
// process's Prometheus endpoint and its last hour of series.
func (h *handlers) processAppMetrics(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	kind, name, ok := h.process(w, r)
	if !ok {
		return
	}
	key := resources.Key(kind, name)
	var url string
	h.d.Store.View(func(st store.State) { url = st.AppMetrics[key] })
	out := map[string]any{"url": url, "series": []any{}}
	if h.d.AppMetrics != nil && url != "" {
		if v, ok := h.d.AppMetrics.Get(key); ok {
			out["last_at"], out["error"], out["dropped"], out["help"] = v.LastAt, v.Error, v.Dropped, v.Help
			if v.Series != nil {
				out["series"] = v.Series
			}
		}
	}
	api.OK(w, http.StatusOK, out)
}

// setProcessAppMetrics: PUT /processes/{kind}/{name}/app-metrics {"url"}
// sets the endpoint to scrape; an empty url stops scraping.
func (h *handlers) setProcessAppMetrics(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	kind, name, ok := h.process(w, r)
	if !ok {
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL != "" {
		if err := appmetrics.ValidURL(req.URL); err != nil {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
			return
		}
	}
	key := resources.Key(kind, name)
	if err := h.d.Store.Update(func(st *store.State) error {
		if req.URL == "" {
			delete(st.AppMetrics, key)
			return nil
		}
		if st.AppMetrics == nil {
			st.AppMetrics = map[string]string{}
		}
		st.AppMetrics[key] = req.URL
		return nil
	}); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if h.d.AppMetrics != nil && req.URL != "" {
		// A first scrape now, so the page can say at once whether it works.
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		h.d.AppMetrics.Now(ctx, key)
	}
	api.OK(w, http.StatusOK, map[string]string{"url": req.URL})
}

// diskUsage: GET /disk-usage: the last measurement of disks, images,
// volumes, buckets and the platform's data. ?refresh=1 starts a new one
// (the answer is still the last; "measuring" says one is running).
func (h *handlers) diskUsage(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.d.DiskUsage == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "disk usage isn't measured on this platform")
		return
	}
	if r.URL.Query().Get("refresh") == "1" {
		go h.d.DiskUsage.Measure(context.WithoutCancel(r.Context()))
	}
	last, running := h.d.DiskUsage.Last()
	api.OK(w, http.StatusOK, map[string]any{"snapshot": last, "measuring": running || r.URL.Query().Get("refresh") == "1"})
}

// memAvailable reads MemAvailable from the host's /proc/meminfo (the
// container's /proc shows the host's memory), in bytes; 0 if it can't.
func memAvailable() uint64 {
	dir := os.Getenv("HOMEFLARE_HOST_PROC")
	if dir == "" {
		dir = "/proc"
	}
	b, err := os.ReadFile(filepath.Join(dir, "meminfo"))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			f := strings.Fields(rest)
			if len(f) > 0 {
				kb, _ := strconv.ParseUint(f[0], 10, 64)
				return kb * 1024
			}
		}
	}
	return 0
}
