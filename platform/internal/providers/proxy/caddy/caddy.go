// Package caddy writes platform-managed routes as Caddyfile snippets that the
// main Caddyfile imports, then reloads Caddy.
//
//	<Dir>/sites.caddy   internal hostnames, served with TLS (ACME DNS-01)
//	<Dir>/public.caddy  public hostnames, matched on the tunnel's :8000 site
//	<Dir>/rules.caddy   redirects and path routes, imported by every site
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
	hostRe = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	// Upstreams: a container or host name, or an IPv4 address, and a port.
	upstreamRe = regexp.MustCompile(`^[a-z0-9.-]+:[0-9]{1,5}$`)
	matchRe    = regexp.MustCompile(`^[A-Za-z0-9/*._~%-]+$`)
	// Redirect targets: an absolute URL without whitespace, quotes or braces.
	targetRe = regexp.MustCompile(`^https?://[^\s"{}\\]+$`)
)

// proxyBlock is a reverse_proxy to upstream with the client IP headers, and
// TLS to the upstream when asked.
func proxyBlock(indent, matcher, upstream string, tls, insecure bool) string {
	return poolBlock(indent, matcher, []string{upstream}, "", tls, insecure)
}

// poolBlock is a reverse_proxy to upstreams. With several, requests are
// spread over them and retried on another while one restarts; app names the
// app for a workerd pool's router (X-Homeflare-App), and makes Caddy wait
// for a restarting instance rather than fail at once.
func poolBlock(indent, matcher string, upstreams []string, app string, tls, insecure bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%sreverse_proxy %s%s {\n%s\timport client_ip\n", indent, matcher, strings.Join(upstreams, " "), indent)
	if app != "" {
		fmt.Fprintf(&b, "%s\theader_up %s %s\n", indent, appHeader, app)
		fmt.Fprintf(&b, "%s\tlb_policy round_robin\n%s\tlb_try_duration 20s\n%s\tlb_try_interval 250ms\n%s\tfail_duration 5s\n", indent, indent, indent, indent)
	}
	if tls {
		fmt.Fprintf(&b, "%s\ttransport http {\n%s\t\ttls\n", indent, indent)
		if insecure {
			fmt.Fprintf(&b, "%s\t\ttls_insecure_skip_verify\n", indent)
		}
		fmt.Fprintf(&b, "%s\t}\n", indent)
	}
	fmt.Fprintf(&b, "%s}\n", indent)
	return b.String()
}

// appHeader names the app for a workerd pool's router.
const appHeader = "X-Homeflare-App"

var appRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62})$`)

// upstreamsOf are a route's or rule's upstreams, checked.
func upstreamsOf(first string, more []string, app string) ([]string, error) {
	ups := append([]string{first}, more...)
	for _, u := range ups {
		if !upstreamRe.MatchString(u) {
			return nil, fmt.Errorf("refusing to write upstream %q", u)
		}
	}
	if app != "" && !appRe.MatchString(app) {
		return nil, fmt.Errorf("refusing to write app %q", app)
	}
	return ups, nil
}

// ContainerEdgePort is Caddy's listener for Workers' containers: Worker
// hostnames only (default domains and internal custom domains). celld's
// fence sends a container's connections to this machine's :443 here, as a
// container on Cloudflare reaches a Worker over the Internet and nothing of
// the network it runs in.
const ContainerEdgePort = 8444

func (c *Caddy) Apply(ctx context.Context, routes []proxy.Route, rules []proxy.Rule) error {
	sorted := append([]proxy.Route(nil), routes...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Host < sorted[j].Host })

	var sites, public, rulesFile, containerSites, containerRules bytes.Buffer
	header := "# Managed by the Homeflare platform. Edits are overwritten.\n"
	sites.WriteString(header)
	public.WriteString(header)
	rulesFile.WriteString(header)
	containerSites.WriteString(header)
	containerRules.WriteString(header)
	containerRule := 0
	for i, r := range sorted {
		// Hostnames and upstreams are validated before they reach this point;
		// checking again keeps anything odd out of the Caddyfile.
		if !hostRe.MatchString(r.Host) || !upstreamRe.MatchString(r.Upstream) {
			return fmt.Errorf("refusing to write route %q -> %q", r.Host, r.Upstream)
		}
		ups, err := upstreamsOf(r.Upstream, r.Upstreams, r.App)
		if err != nil {
			return err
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
			fmt.Fprintf(&public, "}\nhandle @hf_public_%d {\n%s}\n", i, poolBlock("\t", "", ups, r.App, r.UpstreamTLS, r.TLSInsecure))
			continue
		}
		// The container edge (:8444) serves internal Workers' custom domains
		// to Workers' containers; services answer 404 there.
		if r.Service {
			fmt.Fprintf(&containerRules, "@hf_container_%d host %s\nhandle @hf_container_%d {\n\trespond \"Not found\" 404\n}\n", containerRule, r.Host, containerRule)
			containerRule++
		} else {
			fmt.Fprintf(&containerSites, "\n%s:%d {\n\timport worker_logs\n\timport /etc/caddy/edge/container-rules*.caddy\n%s\thandle_errors 502 {\n\t\trespond \"App not running\" 503\n\t}\n}\n",
				r.Host, ContainerEdgePort, poolBlock("\t", "", ups, r.App, false, false))
		}
		fmt.Fprintf(&sites, "\n%s {\n", r.Host)
		// Access logs feed Logs and Metrics for Workers and Services alike.
		sites.WriteString("\timport worker_logs\n")
		sites.WriteString("\timport /etc/caddy/edge/rules*.caddy\n")
		sites.WriteString(poolBlock("\t", "", ups, r.App, r.UpstreamTLS, r.TLSInsecure))
		if r.Service {
			sites.WriteString("\thandle_errors 502 {\n\t\trespond \"Service not reachable\" 502\n\t}\n}\n")
		} else {
			sites.WriteString("\thandle_errors 502 {\n\t\trespond \"App not running\" 503\n\t}\n}\n")
		}
	}

	// Rules are imported at the top of every site Homeflare serves (the
	// default Worker domain, custom domains, services and the tunnel's
	// :8000). Each is a handle block: handle blocks with named matchers run
	// in the order they appear, before the site's own handlers, and only
	// the first that matches runs.
	for i, r := range rules {
		if !hostRe.MatchString(r.Host) || !matchRe.MatchString(r.Path) {
			return fmt.Errorf("refusing to write rule %q %q", r.Host, r.Path)
		}
		var block bytes.Buffer
		fmt.Fprintf(&block, "@hf_rule_%d {\n\thost %s\n\tpath %s\n}\nhandle @hf_rule_%d {\n", i, r.Host, r.Path, i)
		// The container edge gets the rules that keep to Workers: 404s,
		// redirects and Worker routes, not routes to other upstreams.
		forContainers := r.NotFound || r.Redirect != "" || r.Worker
		switch {
		case r.NotFound:
			block.WriteString("\trespond \"Not found\" 404\n")
		case r.Redirect != "":
			if !targetRe.MatchString(r.Redirect) {
				return fmt.Errorf("refusing to write redirect to %q", r.Redirect)
			}
			target := r.Redirect
			if r.KeepURI {
				target = strings.TrimRight(target, "/") + "{uri}"
			}
			fmt.Fprintf(&block, "\tredir %s %d\n", target, r.Status)
		default:
			ups, err := upstreamsOf(r.Upstream, r.Upstreams, r.App)
			if err != nil {
				return err
			}
			block.WriteString(poolBlock("\t", "", ups, r.App, r.UpstreamTLS, r.TLSInsecure))
		}
		block.WriteString("}\n")
		rulesFile.Write(block.Bytes())
		if forContainers {
			containerRules.Write(block.Bytes())
		}
	}

	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return err
	}
	changed := false
	for name, body := range map[string][]byte{
		"sites.caddy": sites.Bytes(), "public.caddy": public.Bytes(), "rules.caddy": rulesFile.Bytes(),
		"container-sites.caddy": containerSites.Bytes(), "container-rules.caddy": containerRules.Bytes(),
	} {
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
