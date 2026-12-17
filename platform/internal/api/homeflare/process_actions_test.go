package homeflare

import (
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
)

// Homeflare's own containers (its pod, Worker runtimes, pools) keep their
// own controls: the process actions refuse them.
func TestOwnedByHomeflare(t *testing.T) {
	for _, tc := range []struct {
		c    podman.Container
		want bool
	}{
		{podman.Container{Name: "homeflare-platform", Pod: "homeflare"}, true},
		{podman.Container{Name: "homeflare-pool-diffinery-1", Unit: "homeflare-pool-diffinery@1.service"}, true},
		{podman.Container{Name: "sidecar", Pod: "homeflare"}, true},
		{podman.Container{Name: "app-web", Pod: "app", Unit: "app-web.service"}, false},
		{podman.Container{Name: "forgejo"}, false},
	} {
		if got := ownedByHomeflare(tc.c); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.c.Name, got, tc.want)
		}
	}
}
