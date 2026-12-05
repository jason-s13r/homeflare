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
	if err := c.Apply(context.Background(), routes, nil); err != nil {
		t.Fatal(err)
	}
	sites, _ := os.ReadFile(filepath.Join(dir, "sites.caddy"))
	public, _ := os.ReadFile(filepath.Join(dir, "public.caddy"))
	if !strings.Contains(string(sites), "tessera.example.com {\n\timport worker_logs\n\timport /etc/caddy/edge/rules*.caddy\n\treverse_proxy runtime-tessera:8080 {\n\t\timport client_ip") || strings.Contains(string(sites), "worker-0001") {
		t.Fatalf("sites.caddy:\n%s", sites)
	}
	if !strings.Contains(string(public), "host worker-0001.example.com") || strings.Contains(string(public), "tessera") {
		t.Fatalf("public.caddy:\n%s", public)
	}
	if r.n != 1 {
		t.Fatalf("reloads = %d", r.n)
	}
	if err := c.Apply(context.Background(), routes, nil); err != nil || r.n != 1 {
		t.Fatalf("unchanged apply reloaded: %d %v", r.n, err)
	}
}

func TestApplyRejectsOddInput(t *testing.T) {
	c := &Caddy{Dir: t.TempDir()}
	for _, r := range []proxy.Route{
		{Host: "evil.com {\n}", Upstream: "runtime-x:8080"},
		{Host: "ok.example.com", Upstream: "runtime-x:8080 { }"},
	} {
		if err := c.Apply(context.Background(), []proxy.Route{r}, nil); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
}

func TestServicesAndRulesSnippets(t *testing.T) {
	dir := t.TempDir()
	c := &Caddy{Dir: dir}
	routes := []proxy.Route{
		{Host: "jelly.example.com", Upstream: "host.containers.internal:8096", Service: true},
		{Host: "nas.example.com", Upstream: "192.168.1.20:5001", Service: true, UpstreamTLS: true, TLSInsecure: true, Public: true},
	}
	rules := []proxy.Rule{
		{Host: "www.example.com", Path: "/old/*", Redirect: "https://www.example.com/new", Status: 308, KeepURI: true},
		{Host: "www.example.com", Path: "/api/*", Upstream: "homeflare-runtime-api:8080", Worker: true},
	}
	if err := c.Apply(context.Background(), routes, rules); err != nil {
		t.Fatal(err)
	}
	sites, _ := os.ReadFile(filepath.Join(dir, "sites.caddy"))
	public, _ := os.ReadFile(filepath.Join(dir, "public.caddy"))
	rf, _ := os.ReadFile(filepath.Join(dir, "rules.caddy"))
	if !strings.Contains(string(sites), "jelly.example.com {\n\timport worker_logs") || !strings.Contains(string(sites), "Service not reachable") {
		t.Errorf("service site:\n%s", sites)
	}
	if !strings.Contains(string(public), "transport http {\n\t\t\ttls\n\t\t\ttls_insecure_skip_verify") {
		t.Errorf("https upstream:\n%s", public)
	}
	if !strings.Contains(string(rf), "handle @hf_rule_0 {\n\tredir https://www.example.com/new{uri} 308") || !strings.Contains(string(rf), "handle @hf_rule_1 {\n\treverse_proxy homeflare-runtime-api:8080") {
		t.Errorf("rules.caddy:\n%s", rf)
	}
	for _, bad := range []proxy.Rule{
		{Host: "www.example.com", Path: "/x", Redirect: "https://x/{system.env}", Status: 301},
		{Host: "www.example.com", Path: "/x y", Redirect: "https://x", Status: 301},
		{Host: "www.example.com", Path: "/x", Upstream: "a:b"},
	} {
		if err := c.Apply(context.Background(), nil, []proxy.Rule{bad}); err == nil {
			t.Errorf("Apply(%+v): want error", bad)
		}
	}
}

// The container edge (:8444) serves internal Workers only: their custom
// domains and Worker-bound rules, with services answering 404.
func TestContainerEdgeSnippets(t *testing.T) {
	dir := t.TempDir()
	c := &Caddy{Dir: dir}
	routes := []proxy.Route{
		{Host: "git.example.com", Upstream: "homeflare-runtime-diffinery:8080"},
		{Host: "pub.example.com", Upstream: "homeflare-runtime-pub:8080", Public: true},
		{Host: "jelly.example.com", Upstream: "host.containers.internal:8096", Service: true},
	}
	rules := []proxy.Rule{
		{Host: "diffinery.example.com", Path: "*", NotFound: true},
		{Host: "www.example.com", Path: "/api/*", Upstream: "homeflare-runtime-api:8080", Worker: true},
		{Host: "www.example.com", Path: "/nas/*", Upstream: "192.168.1.20:5001"},
	}
	if err := c.Apply(context.Background(), routes, rules); err != nil {
		t.Fatal(err)
	}
	sites, _ := os.ReadFile(filepath.Join(dir, "container-sites.caddy"))
	cr, _ := os.ReadFile(filepath.Join(dir, "container-rules.caddy"))
	if !strings.Contains(string(sites), "git.example.com:8444 {\n\timport worker_logs\n\timport /etc/caddy/edge/container-rules*.caddy\n\treverse_proxy homeflare-runtime-diffinery:8080") {
		t.Errorf("Worker custom domain:\n%s", sites)
	}
	if strings.Contains(string(sites), "pub.example.com") || strings.Contains(string(sites), "jelly.example.com") {
		t.Errorf("public domain or service on the container edge:\n%s", sites)
	}
	for _, want := range []string{
		"host jelly.example.com\nhandle @hf_container_0 {\n\trespond \"Not found\" 404",
		"host diffinery.example.com\n\tpath *\n}\nhandle @hf_rule_0 {\n\trespond \"Not found\" 404",
		"handle @hf_rule_1 {\n\treverse_proxy homeflare-runtime-api:8080",
	} {
		if !strings.Contains(string(cr), want) {
			t.Errorf("container-rules.caddy lacks %q:\n%s", want, cr)
		}
	}
	if strings.Contains(string(cr), "192.168.1.20") {
		t.Errorf("a route to a non-Worker upstream reached the container edge:\n%s", cr)
	}
}
