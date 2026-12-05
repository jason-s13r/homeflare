package homeflare

import (
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
)

// TestContainersManager: the manager creates and changes its own containers
// and leaves the rest alone.
func TestContainersManager(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if r := e.do("GET", "/homeflare/v1/containers", tok, nil, ""); r.Status != 503 {
		t.Fatalf("no socket: %d", r.Status)
	}

	sock := filepath.Join(t.TempDir(), "podman.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var calls []string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/v4.0.0/libpod"))
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_, _ = w.Write([]byte(`[
			 {"Id":"1","Names":["uptime"],"Image":"uptime-kuma","State":"running","Labels":{"homeflare.managed":"true"}},
			 {"Id":"2","Names":["homeflare-platform"],"Image":"p","State":"running","PodName":"homeflare"},
			 {"Id":"3","Names":["celld-abc"],"Image":"runner","State":"running","Labels":{"celld.node":"homeflare-runtime-diffinery:8081","celld.class":"RunnerContainer"}},
			 {"Id":"4","Names":["jellyfin"],"Image":"j","State":"exited","Labels":{"PODMAN_SYSTEMD_UNIT":"jellyfin.service"}}
			]`))
		case strings.HasSuffix(r.URL.Path, "/images/pull"):
			_, _ = w.Write([]byte(`{"id":"x"}` + "\n"))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})}
	go srv.Serve(l)
	defer srv.Close()
	e.deps.Podman = podman.New(sock)

	r := e.do("GET", "/homeflare/v1/containers", tok, nil, "")
	var list []struct {
		Name, Owner, Worker, Class string
	}
	if err := json.Unmarshal(r.Result, &list); err != nil || len(list) != 4 {
		t.Fatalf("list: %s", r.Result)
	}
	owners := map[string]string{}
	for _, c := range list {
		owners[c.Name] = c.Owner
		if c.Name == "celld-abc" && (c.Worker != "diffinery" || c.Class != "RunnerContainer") {
			t.Errorf("worker container: %+v", c)
		}
	}
	if owners["uptime"] != "manager" || owners["homeflare-platform"] != "homeflare" || owners["celld-abc"] != "worker" || owners["jellyfin"] != "unit" {
		t.Fatalf("owners: %v", owners)
	}

	if r := e.json("POST", "/homeflare/v1/containers", tok, map[string]any{"name": "homeflare-x", "image": "a"}); r.Status != 400 {
		t.Fatalf("reserved name: %d", r.Status)
	}
	if r := e.json("POST", "/homeflare/v1/containers", tok, map[string]any{"name": "web", "image": "nginx", "restart": "sometimes"}); r.Status != 400 {
		t.Fatalf("bad restart: %d", r.Status)
	}
	if r := e.json("POST", "/homeflare/v1/containers", tok, map[string]any{"name": "web", "image": "nginx", "ports": []map[string]int{{"container_port": 80, "host_port": 8080}}}); !r.Success {
		t.Fatalf("create: %+v", r.Errors)
	}
	if r := e.do("POST", "/homeflare/v1/containers/uptime/restart", tok, nil, ""); !r.Success {
		t.Fatalf("restart: %+v", r.Errors)
	}
	if r := e.do("POST", "/homeflare/v1/containers/jellyfin/stop", tok, nil, ""); r.Status != 403 {
		t.Fatalf("someone else's container: %d", r.Status)
	}
	if r := e.do("DELETE", "/homeflare/v1/containers/missing", tok, nil, ""); r.Status != 404 {
		t.Fatalf("missing: %d", r.Status)
	}
	if r := e.do("DELETE", "/homeflare/v1/containers/uptime", tok, nil, ""); !r.Success {
		t.Fatalf("delete: %+v", r.Errors)
	}
	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(calls, "\n")
	for _, want := range []string{"POST /containers/create", "POST /containers/web/start", "POST /containers/uptime/restart", "DELETE /containers/uptime"} {
		if !strings.Contains(joined, want) {
			t.Errorf("no %q in\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "jellyfin/stop") {
		t.Error("stopped a container Homeflare didn't create")
	}
}
