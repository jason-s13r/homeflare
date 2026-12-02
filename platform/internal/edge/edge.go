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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/dns"
	"github.com/jason-s13r/homeflare/platform/internal/providers/ingress"
	"github.com/jason-s13r/homeflare/platform/internal/providers/proxy"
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
	Log     *slog.Logger
	Now     func() time.Time

	mu sync.Mutex // one change at a time
}

var hostRe = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// Normalize lowercases and trims a hostname and checks it's usable.
func (s *Service) Normalize(name string) (string, error) {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if len(h) > 253 || !hostRe.MatchString(h) {
		return "", fmt.Errorf("%w: %q", ErrInvalid, name)
	}
	if h == s.Domain || h == "api."+s.Domain || h == "dash."+s.Domain {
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
	s.applyRoutes(ctx)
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

// applyRoutes pushes all hostnames to the proxy and public ones to the tunnel.
// Failures are logged and marked on the affected hostnames.
func (s *Service) applyRoutes(ctx context.Context) {
	var all []store.Hostname
	s.Store.View(func(st store.State) { all = st.Hostnames })
	routes := make([]proxy.Route, 0, len(all))
	var public []string
	for _, h := range all {
		routes = append(routes, proxy.Route{Host: h.Name, Upstream: "homeflare-runtime-" + h.App + ":8080", Public: h.Exposure == Public})
		if h.Exposure == Public {
			public = append(public, h.Name)
		}
	}
	if err := s.Proxy.Apply(ctx, routes); err != nil {
		s.Log.Error("apply proxy routes", "err", err)
		s.markAll(func(h *store.Hostname) bool { return true }, "proxy: "+err.Error())
	} else {
		s.clearErrors("proxy: ")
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
