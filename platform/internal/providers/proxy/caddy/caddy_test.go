package caddy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/providers/proxy"
)

type countReloader struct{ n int }

func (c *countReloader) Reload(context.Context) error { c.n++; return nil }

func TestApplyWritesSnippetsAndReloadsOnChange(t *testing.T) {
	dir := t.TempDir()
	r := &countReloader{}
	c := &Caddy{Dir: dir, Reloader: r}
	routes := []proxy.Route{
		{Host: "tessera.example.com", Upstream: "runtime-tessera:8080"},
		{Host: "worker-0001.example.com", Upstream: "homeflare-runtime-hello:8080", Public: true},
	}
	if err := c.Apply(context.Background(), routes); err != nil {
		t.Fatal(err)
	}
	sites, _ := os.ReadFile(filepath.Join(dir, "sites.caddy"))
	public, _ := os.ReadFile(filepath.Join(dir, "public.caddy"))
	if !strings.Contains(string(sites), "tessera.example.com {\n\timport worker_logs\n\treverse_proxy runtime-tessera:8080 {\n\t\timport client_ip") || strings.Contains(string(sites), "worker-0001") {
		t.Fatalf("sites.caddy:\n%s", sites)
	}
	if !strings.Contains(string(public), "host worker-0001.example.com") || strings.Contains(string(public), "tessera") {
		t.Fatalf("public.caddy:\n%s", public)
	}
	if r.n != 1 {
		t.Fatalf("reloads = %d", r.n)
	}
	if err := c.Apply(context.Background(), routes); err != nil || r.n != 1 {
		t.Fatalf("unchanged apply reloaded: %d %v", r.n, err)
	}
}

func TestApplyRejectsOddInput(t *testing.T) {
	c := &Caddy{Dir: t.TempDir()}
	for _, r := range []proxy.Route{
		{Host: "evil.com {\n}", Upstream: "runtime-x:8080"},
		{Host: "ok.example.com", Upstream: "runtime-x:8080 { }"},
	} {
		if err := c.Apply(context.Background(), []proxy.Route{r}); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
}
