package podman

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"path/filepath"
	"strings"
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
		 {"Id":"c","Names":["media-infra"],"IsInfra":true,"PodName":"media","Networks":["homeflare"],
  "Ports":[{"container_port":8096,"host_port":8096,"range":1,"protocol":"tcp"},{"container_port":9696,"host_port":9696,"range":1,"protocol":"tcp"}]},
 {"Id":"e","Names":["media-jellyfin"],"Image":"jellyfin","State":"running","PodName":"media","Labels":{"PODMAN_SYSTEMD_UNIT":"jellyfin.service"},"Networks":[],"Ports":null,"ExposedPorts":{"8096/tcp":[],"8920/tcp":[]}},
		 {"Id":"d","Names":["grafana"],"Image":"grafana","State":"running","Networks":["homeflare"],"Ports":[{"container_port":3000,"host_port":3001,"range":2,"protocol":"tcp"}]}
		]`))
	})}
	go srv.Serve(l)
	defer srv.Close()

	got, err := New(sock).Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0].Name != "grafana" || got[1].Name != "jellyfin" || got[2].Name != "media-jellyfin" || got[3].State != "exited" {
		t.Fatalf("containers = %+v", got)
	}
	// A pod member gets the pod's published ports and network, and keeps
	// the ports its image exposes.
	m := got[2]
	if !m.PodPorts || m.Pod != "media" || len(m.Networks) != 1 || m.Networks[0] != "homeflare" ||
		len(m.Ports) != 3 || m.Ports[0] != (Port{Container: 8096, Host: 8096, Protocol: "tcp"}) || m.Ports[1].Container != 8920 || m.Ports[2].Host != 9696 {
		t.Errorf("pod member = %+v", m)
	}
	j := got[1]
	if j.Unit != "jellyfin.service" || len(j.Ports) != 2 || j.Ports[0] != (Port{Container: 8096, Host: 8096, Protocol: "tcp"}) || j.Ports[1].Container != 8920 || j.Ports[1].Host != 0 {
		t.Errorf("jellyfin = %+v", j)
	}
	if g := got[0]; len(g.Ports) != 2 || g.Ports[1] != (Port{Container: 3001, Host: 3002, Protocol: "tcp"}) {
		t.Errorf("grafana range = %+v", g.Ports)
	}
}

func TestReadLogStream(t *testing.T) {
	frame := func(stream byte, s string) []byte {
		b := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(b[4:], uint32(len(s)))
		return append(b, s...)
	}
	var raw []byte
	raw = append(raw, frame(1, "2026-12-02T20:33:35.5Z hello\n2026-12-02T20:33:36Z sp")...)
	raw = append(raw, frame(2, "2026-12-02T20:33:36Z oops\n")...)
	raw = append(raw, frame(1, "lit line\n")...)
	var got []LogLine
	if err := readLogStream(bufio.NewReader(bytes.NewReader(raw)), func(l LogLine) { got = append(got, l) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Text != "hello" || got[0].Time != 1796243615500 || got[1].Stream != "stderr" || got[1].Text != "oops" || got[2].Text != "split line" {
		t.Fatalf("%+v", got)
	}
	got = nil
	_ = readLogStream(bufio.NewReader(strings.NewReader("2026-12-02T20:33:35Z tty line\n")), func(l LogLine) { got = append(got, l) })
	if len(got) != 1 || got[0].Text != "tty line" {
		t.Fatalf("tty: %+v", got)
	}
}
