package podman

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestManage(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "podman.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var calls []string
	var created map[string]any
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/v4.0.0/libpod")+"?"+r.URL.RawQuery)
		switch {
		case strings.HasSuffix(r.URL.Path, "/images/pull"):
			if strings.Contains(r.URL.RawQuery, "missing-image") {
				_, _ = w.Write([]byte(`{"stream":"Trying to pull..."}` + "\n" + `{"error":"manifest unknown"}` + "\n"))
				return
			}
			_, _ = w.Write([]byte(`{"id":"sha256:abc"}` + "\n"))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &created)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"x","Warnings":[]}`))
		case strings.HasSuffix(r.URL.Path, "/start"):
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/stop"):
			w.WriteHeader(http.StatusNotModified)
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/containers/gone"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"cause":"no such container","message":"no container with name or ID \"gone\" found: no such container","response":404}`))
		case r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`[{"Id":"x"}]`))
		default:
			http.NotFound(w, r)
		}
	})}
	go srv.Serve(l)
	defer srv.Close()
	c := New(sock)
	ctx := context.Background()

	err = c.Create(ctx, Spec{
		Name: "uptime", Image: "docker.io/louislam/uptime-kuma:2", Env: map[string]string{"TZ": "Pacific/Auckland"},
		Ports:   []Port{{Container: 3001, Host: 3001, HostIP: "127.0.0.1"}},
		Volumes: []Volume{{Source: "uptime-data", Dest: "/app/data"}, {Source: "/srv/backups", Dest: "/backups", ReadOnly: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created["name"] != "uptime" || created["restart_policy"] != "always" || created["labels"].(map[string]any)[ManagedLabel] != "true" {
		t.Fatalf("create: %v", created)
	}
	if _, ok := created["Networks"].(map[string]any)["homeflare"]; !ok {
		t.Fatalf("network: %v", created["Networks"])
	}
	if m := created["mounts"].([]any)[0].(map[string]any); m["Source"] != "/srv/backups" || m["Type"] != "bind" {
		t.Fatalf("bind mount: %v", m)
	}
	if v := created["volumes"].([]any)[0].(map[string]any); v["Name"] != "uptime-data" {
		t.Fatalf("named volume: %v", v)
	}
	if !strings.HasSuffix(calls[len(calls)-1], "/containers/uptime/start?") {
		t.Fatalf("not started: %v", calls)
	}
	if err := c.Act(ctx, "uptime", "stop"); err != nil {
		t.Fatalf("stop (already stopped): %v", err)
	}
	if err := c.Act(ctx, "uptime", "pause"); err == nil {
		t.Fatal("unknown action accepted")
	}
	if err := c.Remove(ctx, "uptime"); err != nil {
		t.Fatal(err)
	}
	if err := c.Remove(ctx, "gone"); err == nil || !strings.Contains(err.Error(), "no container") {
		t.Fatalf("remove missing: %v", err)
	}
	if err := c.Create(ctx, Spec{Name: "x", Image: "missing-image"}); err == nil || !strings.Contains(err.Error(), "manifest unknown") {
		t.Fatalf("pull error: %v", err)
	}
}
