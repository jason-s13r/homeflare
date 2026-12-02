package homeflare

import (
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func TestServiceProcess(t *testing.T) {
	cs := []podman.Container{
		{Name: "gitea", Ports: []podman.Port{{Container: 3000, Host: 3000}}},
		{Name: "jellyfin", Pod: "media", PodPorts: true, Ports: []podman.Port{{Container: 8096, Host: 8096}}},
		{Name: "sonarr", Pod: "media", PodPorts: true, Ports: []podman.Port{{Container: 8096, Host: 8096}}},
		{Name: "rustfs", Networks: []string{"homeflare"}},
	}
	for upstream, want := range map[string]string{
		"host.containers.internal:3000": "container:gitea",
		"host.containers.internal:8096": "container:jellyfin",
		"rustfs:9000":                   "container:rustfs",
		"media:8989":                    "container:jellyfin",
		"192.168.1.20:5001":             "",
	} {
		if got := serviceProcess(store.Hostname{Upstream: upstream}, cs); got != want {
			t.Errorf("%s: %q, want %q", upstream, got, want)
		}
	}
	if got := serviceProcess(store.Hostname{Upstream: "x:1", Process: "unit:foo.service"}, cs); got != "unit:foo.service" {
		t.Errorf("explicit: %q", got)
	}
}
