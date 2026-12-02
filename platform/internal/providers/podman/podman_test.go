package podman

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"
)

func TestContainers(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "podman.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v4.0.0/libpod/containers/json" || r.URL.Query().Get("all") != "true" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`[
		 {"Id":"a","Names":["jellyfin"],"Image":"docker.io/jellyfin/jellyfin:latest","State":"running",
		  "Labels":{"PODMAN_SYSTEMD_UNIT":"jellyfin.service"},"Networks":["podman"],
		  "Ports":[{"host_ip":"","container_port":8096,"host_port":8096,"range":1,"protocol":"tcp"},{"container_port":1900,"host_port":1900,"range":1,"protocol":"udp"}],
		  "ExposedPorts":{"8096/tcp":[],"8920/tcp":[]}},
		 {"Id":"b","Names":["stopped-thing"],"Image":"x","State":"exited","Networks":null,"Ports":null},
		 {"Id":"c","Names":["infra"],"IsInfra":true},
		 {"Id":"d","Names":["grafana"],"Image":"grafana","State":"running","Networks":["homeflare"],"Ports":[{"container_port":3000,"host_port":3001,"range":2,"protocol":"tcp"}]}
		]`))
	})}
	go srv.Serve(l)
	defer srv.Close()

	got, err := New(sock).Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Name != "grafana" || got[1].Name != "jellyfin" || got[2].State != "exited" {
		t.Fatalf("containers = %+v", got)
	}
	j := got[1]
	if j.Unit != "jellyfin.service" || len(j.Ports) != 2 || j.Ports[0] != (Port{Container: 8096, Host: 8096, Protocol: "tcp"}) || j.Ports[1].Container != 8920 || j.Ports[1].Host != 0 {
		t.Errorf("jellyfin = %+v", j)
	}
	if g := got[0]; len(g.Ports) != 2 || g.Ports[1] != (Port{Container: 3001, Host: 3002, Protocol: "tcp"}) {
		t.Errorf("grafana range = %+v", g.Ports)
	}
}
