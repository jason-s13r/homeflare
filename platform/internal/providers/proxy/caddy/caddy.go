// Package caddy writes platform-managed routes as Caddyfile snippets that the
// main Caddyfile imports, then reloads Caddy.
//
//	<Dir>/sites.caddy   internal hostnames, served with TLS (ACME DNS-01)
//	<Dir>/public.caddy  public hostnames, matched on the tunnel's :8000 site
//
// The admin API stays private to the Caddy container; reloads go through
// systemd (homeflare-caddy.service's ExecReload runs `caddy reload` inside it).
package caddy

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/providers/proxy"
)

// Reloader makes Caddy load the new files.
type Reloader interface {
	Reload(ctx context.Context) error
}

type Caddy struct {
	Dir      string
	Reloader Reloader
}

var _ proxy.Proxy = (*Caddy)(nil)

var (
	hostRe     = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	upstreamRe = regexp.MustCompile(`^[a-z0-9-]+:[0-9]{1,5}$`)
	matchRe    = regexp.MustCompile(`^[A-Za-z0-9/*._-]+$`)
)

func (c *Caddy) Apply(ctx context.Context, routes []proxy.Route) error {
	sorted := append([]proxy.Route(nil), routes...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Host < sorted[j].Host })

	var sites, public bytes.Buffer
	header := "# Managed by the Homeflare platform. Edits are overwritten.\n"
	sites.WriteString(header)
	public.WriteString(header)
	for i, r := range sorted {
		// Hostnames and upstreams are validated before they reach this point;
		// checking again keeps anything odd out of the Caddyfile.
		if !hostRe.MatchString(r.Host) || !upstreamRe.MatchString(r.Upstream) {
			return fmt.Errorf("refusing to write route %q -> %q", r.Host, r.Upstream)
		}
		if r.Public {
			for _, v := range append(append([]string(nil), r.Paths...), r.Methods...) {
				if !matchRe.MatchString(v) {
					return fmt.Errorf("refusing to write route %q with matcher %q", r.Host, v)
				}
			}
			fmt.Fprintf(&public, "@hf_public_%d {\n\thost %s\n", i, r.Host)
			if len(r.Paths) > 0 {
				fmt.Fprintf(&public, "\tpath %s\n", strings.Join(r.Paths, " "))
			}
			if len(r.Methods) > 0 {
				fmt.Fprintf(&public, "\tmethod %s\n", strings.Join(r.Methods, " "))
			}
			fmt.Fprintf(&public, "}\nhandle @hf_public_%d {\n\treverse_proxy %s {\n\t\timport client_ip\n\t}\n}\n", i, r.Upstream)
			continue
		}
		fmt.Fprintf(&sites, "\n%s {\n\timport worker_logs\n\treverse_proxy %s {\n\t\timport client_ip\n\t}\n\thandle_errors 502 {\n\t\trespond \"App not running\" 503\n\t}\n}\n", r.Host, r.Upstream)
	}

	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return err
	}
	changed := false
	for name, body := range map[string][]byte{"sites.caddy": sites.Bytes(), "public.caddy": public.Bytes()} {
		ch, err := writeIfChanged(filepath.Join(c.Dir, name), body)
		if err != nil {
			return err
		}
		changed = changed || ch
	}
	if !changed || c.Reloader == nil {
		return nil
	}
	return c.Reloader.Reload(ctx)
}

func writeIfChanged(path string, body []byte) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, body) {
		return false, nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}
