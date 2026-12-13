// Package edge manages custom domains: it records which hostname goes to
// which app, configures the reverse proxy, keeps DNS records in step and, for
// public hostnames, the tunnel's ingress.
//
// Internal hostnames get a DNS-only record pointing at the edge's LAN address
// and are served by Caddy with TLS. Public hostnames get a record pointing at
// the tunnel and arrive through it.
package edge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/dns"
	"github.com/jason-s13r/homeflare/platform/internal/providers/ingress"
	"github.com/jason-s13r/homeflare/platform/internal/providers/proxy"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime/pool"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

const (
	Internal = "internal"
	Public   = "public"
)

var (
	ErrInvalid  = errors.New("invalid hostname")
	ErrNotFound = errors.New("hostname not found")
	ErrInUse    = errors.New("hostname is used by another app")
	ErrNoTunnel = errors.New("public hostnames need a Cloudflare Tunnel (set TUNNEL_TOKEN)")
)

type Service struct {
	Store   *store.Store
	Proxy   proxy.Proxy
	DNS     dns.DNS         // optional: without it, DNS is left to the user
	Ingress ingress.Ingress // optional: without it, hostnames can't be public
	Domain  string          // default Worker domain, e.g. homeflare.example.com
	EdgeIP  string          // where internal hostnames should resolve (Caddy's LAN IP)
	// Platform is the platform's address as Caddy reaches it (localhost:8787
	// in the pod), for the public webhook hostname.
	Platform string
	// LocalDNS, when set, answers the internal hostnames on the LAN and
	// the tailnet (Homeflare's resolver).
	LocalDNS interface {
		SetHosts(ctx context.Context, hosts []string)
	}
	Log *slog.Logger
	Now func() time.Time

	mu sync.Mutex // one change at a time
}

var hostRe = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// Normalize lowercases and trims a hostname and checks it's usable.
func (s *Service) Normalize(name string) (string, error) {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if len(h) > 253 || !hostRe.MatchString(h) {
		return "", fmt.Errorf("%w: %q", ErrInvalid, name)
	}
	if h == s.Domain || h == "api."+s.Domain || h == "dash."+s.Domain || h == "mcp."+s.Domain {
		return "", fmt.Errorf("%w: %q is reserved for Homeflare", ErrInvalid, h)
	}
	return h, nil
}

// List returns hostnames, optionally for one app, sorted by name.
func (s *Service) List(app string) []store.Hostname {
	var out []store.Hostname
	s.Store.View(func(st store.State) {
		for _, h := range st.Hostnames {
			if app == "" || h.App == app {
				out = append(out, h)
			}
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Put routes name to app with the given exposure (empty keeps the current
// one, or internal for a new hostname). Validation and conflicts return an
// error; problems applying DNS/tunnel are recorded on the hostname's status.
func (s *Service) Put(ctx context.Context, name, app, exposure, source string) (store.Hostname, error) {
	name, err := s.Normalize(name)
	if err != nil {
		return store.Hostname{}, err
	}
	if !wrangler.ValidName(app) {
		return store.Hostname{}, fmt.Errorf("invalid app name %q", app)
	}
	if exposure != "" && exposure != Internal && exposure != Public {
		return store.Hostname{}, fmt.Errorf("exposure must be %q or %q", Internal, Public)
	}
	if exposure == Public && s.Ingress == nil {
		return store.Hostname{}, ErrNoTunnel
	}
	if s.isWebhookHost(name) {
		return store.Hostname{}, fmt.Errorf("%s is the webhook or MCP hostname", name)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	var h store.Hostname
	err = s.Store.Update(func(st *store.State) error {
		existing := st.FindHostname(name)
		if existing == nil {
			if exposure == "" {
				exposure = Internal
			}
			st.Hostnames = append(st.Hostnames, store.Hostname{
				ID: auth.NewID(), Name: name, App: app, Exposure: exposure, Source: source,
				CreatedOn: now, ModifiedOn: now, Status: "pending",
			})
			h = st.Hostnames[len(st.Hostnames)-1]
			return nil
		}
		if existing.App != app {
			return fmt.Errorf("%w (%s → %s)", ErrInUse, name, existing.App)
		}
		if exposure != "" {
			existing.Exposure = exposure
		}
		if source == "manual" {
			existing.Source = source // a route-sourced hostname becomes manual once edited
		}
		existing.ModifiedOn = now
		h = *existing
		return nil
	})
	if err != nil {
		return store.Hostname{}, err
	}
	s.saveStatus(s.syncDNS(ctx, h))
	s.applyRoutes(ctx) // may mark the hostname as errored
	var out store.Hostname
	s.Store.View(func(st store.State) {
		if x := st.FindHostname(name); x != nil {
			out = *x
		}
	})
	return out, nil
}

// Delete removes a hostname, its DNS record and its routes.
func (s *Service) Delete(ctx context.Context, name string) error {
	name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	s.mu.Lock()
	defer s.mu.Unlock()
	var h *store.Hostname
	s.Store.View(func(st store.State) {
		if x := st.FindHostname(name); x != nil {
			h = x
		}
	})
	if h == nil {
		return ErrNotFound
	}
	if s.DNS != nil && h.DNSRecordID != "" {
		if err := s.DNS.Delete(ctx, dns.Ref{ZoneID: h.ZoneID, ID: h.DNSRecordID}); err != nil {
			return fmt.Errorf("delete DNS record: %w", err)
		}
	}
	err := s.Store.Update(func(st *store.State) error {
		kept := st.Hostnames[:0]
		for _, x := range st.Hostnames {
			if x.Name != name {
				kept = append(kept, x)
			}
		}
		st.Hostnames = kept
		// Rules for a hostname that's gone go with it.
		st.Rules = slices.DeleteFunc(st.Rules, func(r store.Rule) bool { return r.Host == name })
		return nil
	})
	if err != nil {
		return err
	}
	s.applyRoutes(ctx)
	return nil
}

// Apply pushes every hostname to the proxy and tunnel (e.g. at startup).
func (s *Service) Apply(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropCoveredRecords(ctx)
	s.ensureS3Record(ctx)
	s.applyRoutes(ctx)
}

// ensureS3Record points *.r2.<domain> (R2's S3 API, one name per account)
// at Caddy: two levels below the domain, the domain's wildcard misses it.
func (s *Service) ensureS3Record(ctx context.Context) {
	if s.Domain == "" || s.DNS == nil || s.EdgeIP == "" {
		return
	}
	name := "*.r2." + s.Domain
	var h store.Hostname
	s.Store.View(func(st store.State) {
		if st.S3Host != nil {
			h = *st.S3Host
		}
	})
	if h.Name == name && h.DNSRecordID != "" && h.Status == "active" {
		return
	}
	if h.Name != name {
		h = store.Hostname{ID: auth.NewID(), Name: name, CreatedOn: s.Now()}
	}
	h.Exposure, h.Source, h.ModifiedOn = Internal, "s3", s.Now()
	h = s.syncDNS(ctx, h)
	if h.Error != "" && s.Log != nil {
		s.Log.Warn("S3 API DNS record", "name", name, "err", h.Error)
	}
	_ = s.Store.Update(func(st *store.State) error {
		st.S3Host = &h
		return nil
	})
}

// dropCoveredRecords deletes the DNS records of internal names that the
// *.<domain> wildcard covers (made before they relied on it).
func (s *Service) dropCoveredRecords(ctx context.Context) {
	var covered []store.Hostname
	s.Store.View(func(st store.State) {
		for _, h := range st.Hostnames {
			if h.Exposure != Public && h.DNSRecordID != "" && s.Domain != "" && levelsBelow(h.Name, s.Domain) == 1 {
				covered = append(covered, h)
			}
		}
	})
	for _, h := range covered {
		h = s.syncDNS(ctx, h)
		s.saveStatus(h)
		if s.Log != nil {
			s.Log.Info("dropped a DNS record the wildcard covers", "host", h.Name, "status", h.Status, "err", h.Error)
		}
	}
}

// FromRoutes adds hostnames from a deployed Wrangler config's routes and
// returns warnings for routes Homeflare can't serve.
func (s *Service) FromRoutes(ctx context.Context, app string, routes []wrangler.Route) []string {
	var warnings []string
	for _, r := range routes {
		host, path := splitPattern(r.Pattern)
		if strings.HasPrefix(host, "*") {
			warnings = append(warnings, fmt.Sprintf("route %q: wildcard hostnames aren't supported", r.Pattern))
			continue
		}
		if path != "" && path != "/" && path != "/*" {
			warnings = append(warnings, fmt.Sprintf("route %q: path routes aren't supported; add %s as a custom domain to serve the whole hostname", r.Pattern, host))
			continue
		}
		h, err := s.Put(ctx, host, app, "", "route")
		switch {
		case err != nil:
			warnings = append(warnings, fmt.Sprintf("route %q: %v", r.Pattern, err))
		case h.Status == "error":
			warnings = append(warnings, fmt.Sprintf("route %q: %s", r.Pattern, h.Error))
		}
	}
	return warnings
}

func splitPattern(p string) (host, path string) {
	p = strings.TrimPrefix(strings.TrimPrefix(p, "https://"), "http://")
	if i := strings.Index(p, "/"); i >= 0 {
		return p[:i], p[i:]
	}
	return p, ""
}

// syncDNS creates/updates the hostname's record and returns it with status set.
func (s *Service) syncDNS(ctx context.Context, h store.Hostname) store.Hostname {
	h.Status, h.Error, h.Note, h.Warning = "active", "", "", ""
	// An internal name one level below the domain resolves through the
	// *.<domain> record install needs, so it gets no record of its own:
	// records name hosts for anyone who lists or guesses them. A record
	// left from before goes.
	if h.Exposure != Public && s.Domain != "" && levelsBelow(h.Name, s.Domain) == 1 {
		if h.DNSRecordID != "" && s.DNS != nil {
			if err := s.DNS.Delete(ctx, dns.Ref{ZoneID: h.ZoneID, ZoneName: h.ZoneName, ID: h.DNSRecordID}); err != nil {
				h.Status, h.Error = "error", "delete the old DNS record: "+err.Error()
				return h
			}
			h.ZoneID, h.ZoneName, h.DNSRecordID = "", "", ""
		}
		return h
	}
	if s.DNS == nil {
		h.Note = "DNS isn't managed (no CF_API_TOKEN): point " + h.Name + " at Homeflare yourself."
		return h
	}
	var rec dns.Record
	if h.Exposure == Public {
		typ, content, proxied := s.Ingress.Target()
		rec = dns.Record{Name: h.Name, Type: typ, Content: content, Proxied: proxied}
	} else {
		if s.EdgeIP == "" {
			h.Note = "Set HOMEFLARE_EDGE_IP so Homeflare can create the DNS record, or point " + h.Name + " at Caddy's LAN address yourself."
			return h
		}
		typ := "A"
		if ip := net.ParseIP(s.EdgeIP); ip != nil && ip.To4() == nil {
			typ = "AAAA"
		}
		rec = dns.Record{Name: h.Name, Type: typ, Content: s.EdgeIP}
	}
	var prev *dns.Ref
	if h.DNSRecordID != "" {
		prev = &dns.Ref{ZoneID: h.ZoneID, ZoneName: h.ZoneName, ID: h.DNSRecordID}
	}
	ref, err := s.DNS.Upsert(ctx, rec, prev)
	if err != nil {
		h.Status, h.Error = "error", err.Error()
		return h
	}
	h.ZoneID, h.ZoneName, h.DNSRecordID = ref.ZoneID, ref.ZoneName, ref.ID
	if rec.Proxied && levelsBelow(h.Name, ref.ZoneName) > 1 {
		h.Warning = h.Name + " is more than one level below " + ref.ZoneName +
			": Cloudflare's free Universal SSL certificate covers " + ref.ZoneName + " and *." + ref.ZoneName +
			" only, so browsers will get a TLS error. Use a name like " + firstLabel(h.Name) + "." + ref.ZoneName +
			", or add an Advanced Certificate for it in Cloudflare."
	}
	return h
}

// levelsBelow counts how many labels name has below zone ("a.b.example.com"
// under "example.com" is 2). It returns 0 when name isn't in zone.
func levelsBelow(name, zone string) int {
	name, zone = strings.TrimSuffix(name, "."), strings.TrimSuffix(zone, ".")
	if zone == "" || !strings.HasSuffix(name, "."+zone) {
		return 0
	}
	return strings.Count(strings.TrimSuffix(name, "."+zone), ".") + 1
}

func firstLabel(name string) string {
	if i := strings.Index(name, "."); i >= 0 {
		return name[:i]
	}
	return name
}

// applyRoutes pushes all hostnames and rules to the proxy and public ones
// to the tunnel. Failures are logged and marked on the affected hostnames.
func (s *Service) applyRoutes(ctx context.Context) {
	// Archived Workers' domains stay listed but aren't served.
	var all []store.Hostname
	var hooks, mcp, apiHost *store.WebhookEndpoint
	var rules []proxy.Rule
	targets := map[string]target{}
	s.Store.View(func(st store.State) {
		for _, h := range st.Hostnames {
			if a := st.FindApp(h.App); h.IsService() || a == nil || !a.Archived {
				all = append(all, h)
			}
		}
		hooks, mcp, apiHost = st.Webhooks, st.MCP, st.API
		rules = append(s.defaultDomainRules(st), proxyRules(st)...)
		for _, h := range all {
			targets[h.App] = appTarget(&st, h.App)
		}
	})
	routes := make([]proxy.Route, 0, len(all)+1)
	var public []string
	if hooks != nil && hooks.Enabled && s.Platform != "" {
		routes = append(routes, proxy.Route{
			Host: hooks.Host.Name, Upstream: s.Platform, Public: true,
			Paths: []string{WebhookPath}, Methods: []string{"POST"},
		})
		public = append(public, hooks.Host.Name)
	}
	if mcp != nil && mcp.Enabled && s.Platform != "" {
		routes = append(routes, proxy.Route{Host: mcp.Host.Name, Upstream: s.Platform, Public: true, Paths: MCPPaths})
		public = append(public, mcp.Host.Name)
	}
	if apiHost != nil && apiHost.Enabled && s.Platform != "" {
		routes = append(routes, proxy.Route{Host: apiHost.Host.Name, Upstream: s.Platform, Public: true, Paths: APIPaths})
		public = append(public, apiHost.Host.Name)
	}
	for _, h := range all {
		t := targets[h.App]
		r := proxy.Route{Host: h.Name, Upstream: t.first, Upstreams: t.more, App: t.app, Public: h.Exposure == Public}
		if h.IsService() {
			r.Upstream, r.Service, r.UpstreamTLS, r.TLSInsecure = h.Upstream, true, h.UpstreamTLS, h.TLSInsecure
		}
		routes = append(routes, r)
		if h.Exposure == Public {
			public = append(public, h.Name)
		}
	}
	if err := s.Proxy.Apply(ctx, routes, rules); err != nil {
		s.Log.Error("apply proxy routes", "err", err)
		s.markAll(func(h *store.Hostname) bool { return true }, "proxy: "+err.Error())
	} else {
		s.clearErrors("proxy: ")
	}
	if s.LocalDNS != nil {
		var internal []string
		for _, h := range all {
			if h.Exposure != Public {
				internal = append(internal, h.Name)
			}
		}
		s.LocalDNS.SetHosts(ctx, internal)
	}
	if s.Ingress != nil {
		if err := s.Ingress.SetHostnames(ctx, public); err != nil {
			s.Log.Error("apply tunnel ingress", "err", err)
			s.markAll(func(h *store.Hostname) bool { return h.Exposure == Public }, "tunnel: "+err.Error())
		} else {
			s.clearErrors("tunnel: ")
		}
	}
}

// defaultDomainRules answer 404 at <app>.<domain> for Workers whose default
// domain is off (Wrangler's workers_dev: false), ahead of every other rule.
func (s *Service) defaultDomainRules(st store.State) []proxy.Rule {
	var out []proxy.Rule
	if s.Domain == "" {
		return nil
	}
	// A hostname of its own that is also a default domain (a Worker named
	// for it) is served as that hostname, not as a default domain.
	own := map[string]bool{}
	for _, h := range st.Hostnames {
		own[strings.ToLower(h.Name)] = true
	}
	for _, a := range st.Apps {
		if own[strings.ToLower(a.Name+"."+s.Domain)] {
			continue
		}
		if a.NoDefaultDomain {
			out = append(out, proxy.Rule{Host: a.Name + "." + s.Domain, Path: "*", NotFound: true})
			continue
		}
		// A pool's app isn't homeflare-runtime-<app>, which the wildcard
		// site assumes: its default domain goes to the pool.
		if t := appTarget(&st, a.Name); t.app != "" && !a.Archived {
			out = append(out, proxy.Rule{Host: a.Name + "." + s.Domain, Path: "*", Upstream: t.first, Upstreams: t.more, App: t.app, Worker: true})
		}
	}
	return out
}

// target is where an app's requests go: its runtime container, or its
// pool's instances, which need the app named (X-Homeflare-App).
type target struct {
	first string
	more  []string
	app   string
}

func appTarget(st *store.State, app string) target {
	if a := st.FindApp(app); a != nil && a.Runtime == store.PoolRuntime && a.Pool != "" {
		if p := st.FindPool(a.Pool); p != nil {
			var ups []string
			for n := 1; n <= p.InstanceCount(); n++ {
				ups = append(ups, fmt.Sprintf("%s:%d", pool.Instance(p.Name, n), pool.HTTPPort))
			}
			return target{first: ups[0], more: ups[1:], app: app}
		}
	}
	return target{first: "homeflare-runtime-" + app + ":8080"}
}

// proxyRules turns the enabled rules into proxy rules, in order. Rules for
// archived Workers' hosts or targets are left out.
func proxyRules(st store.State) []proxy.Rule {
	list := append([]store.Rule(nil), st.Rules...)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Order < list[j].Order })
	var out []proxy.Rule
	for _, r := range list {
		if !r.Enabled {
			continue
		}
		pr := proxy.Rule{Host: r.Host, Path: r.Path}
		switch r.Action {
		case RuleRedirect:
			pr.Redirect, pr.Status, pr.KeepURI = r.Target, r.Status, r.KeepURI
		case RuleWorker:
			if a := st.FindApp(r.Target); a == nil || a.Archived {
				continue
			}
			t := appTarget(&st, r.Target)
			pr.Upstream, pr.Upstreams, pr.App, pr.Worker = t.first, t.more, t.app, true
		case RuleUpstream:
			pr.Upstream, pr.UpstreamTLS, pr.TLSInsecure = r.Target, r.UpstreamTLS, r.TLSInsecure
		default:
			continue
		}
		out = append(out, pr)
	}
	return out
}

// clearErrors resolves earlier proxy/tunnel errors once applying succeeds.
func (s *Service) clearErrors(prefix string) {
	_ = s.Store.Update(func(st *store.State) error {
		for i := range st.Hostnames {
			if h := &st.Hostnames[i]; h.Status == "error" && strings.HasPrefix(h.Error, prefix) {
				h.Status, h.Error = "active", ""
			}
		}
		return nil
	})
}

func (s *Service) markAll(match func(*store.Hostname) bool, msg string) {
	_ = s.Store.Update(func(st *store.State) error {
		for i := range st.Hostnames {
			if match(&st.Hostnames[i]) {
				st.Hostnames[i].Status, st.Hostnames[i].Error = "error", msg
			}
		}
		return nil
	})
}

// saveStatus stores the result of syncDNS on the hostname.
func (s *Service) saveStatus(h store.Hostname) {
	_ = s.Store.Update(func(st *store.State) error {
		if x := st.FindHostname(h.Name); x != nil {
			x.ZoneID, x.ZoneName, x.DNSRecordID = h.ZoneID, h.ZoneName, h.DNSRecordID
			x.Status, x.Error, x.Note, x.Warning = h.Status, h.Error, h.Note, h.Warning
		}
		return nil
	})
}

// WebhookPath is the only path the public webhook hostname passes on.
const WebhookPath = "/homeflare/v1/apps/*/git/webhook"

// isWebhookHost reports whether name is the webhook or MCP hostname.
func (s *Service) isWebhookHost(name string) bool {
	found := false
	s.Store.View(func(st store.State) {
		for _, e := range []*store.WebhookEndpoint{st.Webhooks, st.MCP, st.API} {
			found = found || (e != nil && e.Host.Name == name)
		}
	})
	return found
}

// Webhooks is the public webhook hostname setting (zero if never set).
func (s *Service) Webhooks() store.WebhookEndpoint {
	var out store.WebhookEndpoint
	s.Store.View(func(st store.State) {
		if st.Webhooks != nil {
			out = *st.Webhooks
		}
	})
	return out
}

// CanPublish reports whether public hostnames are possible (a tunnel is set up).
func (s *Service) CanPublish() bool { return s != nil && s.Ingress != nil }

// MCPPaths are the paths the public MCP hostname passes on: the MCP
// endpoint and its OAuth sign-in.
var MCPPaths = []string{"/mcp", "/oauth/*", "/.well-known/oauth-*"}

// MCP is the public MCP hostname setting (zero if never set).
func (s *Service) MCP() store.WebhookEndpoint {
	var out store.WebhookEndpoint
	s.Store.View(func(st store.State) {
		if st.MCP != nil {
			out = *st.MCP
		}
	})
	return out
}

// APIPaths are the paths the public API hostname passes on.
var APIPaths = []string{"/client/v4", "/client/v4/*", "/homeflare/v1/*"}

// API is the public API hostname setting (zero if never set).
func (s *Service) API() store.WebhookEndpoint {
	var out store.WebhookEndpoint
	s.Store.View(func(st store.State) {
		if st.API != nil {
			out = *st.API
		}
	})
	return out
}

// SetAPI turns the public API hostname on or off, or renames it: a Caddy
// route that passes only APIPaths to the platform.
func (s *Service) SetAPI(ctx context.Context, name string, enabled bool) (store.WebhookEndpoint, error) {
	return s.setEndpoint(ctx, name, enabled, "api", s.API, func(st *store.State) **store.WebhookEndpoint { return &st.API })
}

// SetWebhooks turns the public webhook hostname on or off, or renames it.
// On, it gets a DNS record through the tunnel and a Caddy route that passes
// only POSTs to WebhookPath to the platform. Off, the record and route go.
func (s *Service) SetWebhooks(ctx context.Context, name string, enabled bool) (store.WebhookEndpoint, error) {
	return s.setEndpoint(ctx, name, enabled, "webhooks", s.Webhooks, func(st *store.State) **store.WebhookEndpoint { return &st.Webhooks })
}

// SetMCP turns the public MCP hostname on or off, or renames it: a Caddy
// route that passes only MCPPaths to the platform.
func (s *Service) SetMCP(ctx context.Context, name string, enabled bool) (store.WebhookEndpoint, error) {
	return s.setEndpoint(ctx, name, enabled, "mcp", s.MCP, func(st *store.State) **store.WebhookEndpoint { return &st.MCP })
}

func (s *Service) setEndpoint(ctx context.Context, name string, enabled bool, source string, get func() store.WebhookEndpoint, field func(*store.State) **store.WebhookEndpoint) (store.WebhookEndpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := get()
	if name == "" {
		name = cur.Host.Name
	}
	if name != "" {
		n, err := s.Normalize(name)
		if err != nil {
			return cur, err
		}
		name = n
	}
	if enabled {
		if name == "" {
			return cur, errors.New("choose a hostname")
		}
		if s.Ingress == nil {
			return cur, ErrNoTunnel
		}
		var taken string
		s.Store.View(func(st store.State) {
			if st.FindHostname(name) != nil {
				taken = "a Worker's domain"
			}
			for _, e := range []*store.WebhookEndpoint{st.Webhooks, st.MCP, st.API} {
				if e != nil && e.Host.Source != source && e.Host.Name == name {
					taken = "used by " + e.Host.Source
				}
			}
		})
		if taken != "" {
			return cur, fmt.Errorf("%s is already %s", name, taken)
		}
	}
	// The old record goes when the endpoint is turned off or renamed.
	if cur.Host.DNSRecordID != "" && s.DNS != nil && (!enabled || cur.Host.Name != name) {
		if err := s.DNS.Delete(ctx, dns.Ref{ZoneID: cur.Host.ZoneID, ID: cur.Host.DNSRecordID}); err != nil {
			return cur, fmt.Errorf("delete DNS record for %s: %w", cur.Host.Name, err)
		}
		cur.Host.ZoneID, cur.Host.ZoneName, cur.Host.DNSRecordID = "", "", ""
	}
	now := s.Now()
	h := cur.Host
	if h.Name != name {
		h = store.Hostname{ID: auth.NewID(), Name: name, CreatedOn: now}
	}
	h.Exposure, h.Source, h.ModifiedOn = Public, source, now
	if enabled {
		h = s.syncDNS(ctx, h)
	} else {
		h.Status, h.Error, h.Note, h.Warning = "disabled", "", "", ""
	}
	out := store.WebhookEndpoint{Enabled: enabled, Host: h}
	if err := s.Store.Update(func(st *store.State) error {
		*field(st) = &out
		return nil
	}); err != nil {
		return cur, err
	}
	s.applyRoutes(ctx)
	return out, nil
}
