package hostinfo

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func find(r Result, name string) *Candidate {
	for i := range r.Candidates {
		if r.Candidates[i].Name == name {
			return &r.Candidates[i]
		}
	}
	return nil
}

func TestParse(t *testing.T) {
	r := Parse("testdata/sample")
	if len(r.Warnings) != 0 {
		t.Errorf("warnings: %v", r.Warnings)
	}
	jf := find(r, "jellyfin")
	if jf == nil || jf.Kind != "container" || jf.Unit != "jellyfin.service" || len(jf.Ports) != 1 || jf.Ports[0].Upstream != "host.containers.internal:8096" {
		t.Errorf("jellyfin = %+v", jf)
	}
	if g := find(r, "grafana"); g == nil || !g.Ports[0].Loopback || g.Ports[0].Port != 3001 {
		t.Errorf("grafana = %+v", g)
	}
	// On the homeflare network: reached by name and container port.
	if v := find(r, "vaultwarden"); v == nil || v.Ports[0].Upstream != "vaultwarden:80" {
		t.Errorf("vaultwarden = %+v", v)
	}
	// No published ports and nothing known about its ports: left out.
	if find(r, "paperless") != nil {
		t.Error("paperless has no ports to offer")
	}
	for _, own := range []string{"homeflare-caddy", "homeflare-runtime-tessera", "rootlessport"} {
		if find(r, own) != nil {
			t.Errorf("%s shouldn't be offered", own)
		}
	}
	dev := find(r, "dashboard-dev")
	if dev == nil || dev.Kind != "service" || dev.Unit != "dashboard-dev.service" || dev.Detail != "python3" || len(dev.Ports) != 1 || dev.Ports[0].Loopback {
		t.Errorf("dashboard-dev = %+v", dev)
	}
	if o := find(r, "ollama"); o == nil || !o.Ports[0].Loopback || o.Unit != "ollama.service" {
		t.Errorf("ollama = %+v", o)
	}
	// A desktop app's scope isn't a service unit: named by its process.
	if k := find(r, "krfb"); k == nil || k.Unit != "" || k.Ports[0].Port != 5900 {
		t.Errorf("krfb = %+v", k)
	}
	if r.Candidates[0].Kind != "container" || r.Candidates[len(r.Candidates)-1].Kind != "service" {
		t.Error("containers should come first")
	}
}

func TestLocalRunsScript(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	r, err := Local{Dir: t.TempDir()}.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Without podman or ss here, it reports why rather than failing.
	if _, err := exec.LookPath("podman"); err != nil && !strings.Contains(strings.Join(r.Warnings, " "), "podman") {
		t.Errorf("warnings = %v", r.Warnings)
	}
}

func TestHostScript(t *testing.T) {
	s := Systemd{Podman: "/usr/bin/podman", Volume: "homeflare-builds", Dir: "/builds"}.hostScript("abc")
	if !strings.Contains(s, `/usr/bin/podman volume inspect homeflare-builds --format '{{.Mountpoint}}'`) || !strings.Contains(s, `set -- "$mp/.discover-abc"`) {
		t.Errorf("script:\n%s", s)
	}
	if out, err := exec.Command("sh", "-n", "-c", s).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v %s", err, out)
	}
	_ = os.Remove
}
