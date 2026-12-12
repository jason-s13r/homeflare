package edge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Services give things that aren't Workers (an app on the host at :8024, a
// NAS on the LAN, RustFS's S3 port) a hostname with Homeflare's TLS and DNS,
// internal by default or public through the tunnel.

// ServiceInput describes a service.
type ServiceInput struct {
	Name        string `json:"name"`
	Upstream    string `json:"upstream"` // host:port, http://host:port or https://host:port
	TLSInsecure bool   `json:"tls_insecure"`
	Exposure    string `json:"exposure"`
	Description string `json:"description"`
	Process     string `json:"process"` // container:<name> | unit:<name>.service | empty
}

var processRef = regexp.MustCompile(`^(container:[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}|unit:[a-zA-Z0-9:_.@\\-]{1,250}\.service)$`)

var upstreamHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,252}[a-z0-9])?$`)

// ParseUpstream reads "host:port", "http://host:port" or "https://host[:port]"
// into host:port and whether to use TLS. A missing port means 80 or 443.
func ParseUpstream(raw string) (hostport string, tls bool, err error) {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		return "", false, fmt.Errorf("the address must be host:port, like host.containers.internal:8024 or 192.168.1.20:5001")
	}
	host, port := u.Hostname(), u.Port()
	if strings.Contains(host, ":") {
		return "", false, errors.New("IPv6 upstreams aren't supported yet: use a name or an IPv4 address")
	}
	if !upstreamHost.MatchString(host) {
		return "", false, fmt.Errorf("%q isn't a host name or IPv4 address", host)
	}
	if port == "" {
		port = map[bool]string{true: "443", false: "80"}[u.Scheme == "https"]
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", false, fmt.Errorf("%q isn't a port", port)
	}
	return net.JoinHostPort(host, port), u.Scheme == "https", nil
}

// Services lists the service hostnames.
func (s *Service) Services() []store.Hostname {
	var out []store.Hostname
	s.Store.View(func(st store.State) {
		for _, h := range st.Hostnames {
			if h.IsService() {
				out = append(out, h)
			}
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// PutService adds or changes a service hostname.
func (s *Service) PutService(ctx context.Context, in ServiceInput) (store.Hostname, error) {
	name, err := s.Normalize(in.Name)
	if err != nil {
		return store.Hostname{}, err
	}
	upstream, tls, err := ParseUpstream(in.Upstream)
	if err != nil {
		return store.Hostname{}, err
	}
	in.Process = strings.TrimSpace(in.Process)
	if in.Process != "" && !processRef.MatchString(in.Process) {
		return store.Hostname{}, fmt.Errorf("process must be container:<name> or unit:<name>.service")
	}
	exposure := in.Exposure
	if exposure == "" {
		exposure = Internal
	}
	if exposure != Internal && exposure != Public {
		return store.Hostname{}, fmt.Errorf("exposure must be %q or %q", Internal, Public)
	}
	if exposure == Public && s.Ingress == nil {
		return store.Hostname{}, ErrNoTunnel
	}
	if s.isWebhookHost(name) {
		return store.Hostname{}, fmt.Errorf("%s is the webhook or MCP hostname", name)
	}
	if s.Domain != "" && (name == "api."+s.Domain || name == "dash."+s.Domain || name == "mcp."+s.Domain) {
		return store.Hostname{}, fmt.Errorf("%s is Homeflare's own", name)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	var h store.Hostname
	err = s.Store.Update(func(st *store.State) error {
		existing := st.FindHostname(name)
		if existing == nil {
			st.Hostnames = append(st.Hostnames, store.Hostname{ID: auth.NewID(), Name: name, Source: "service", CreatedOn: now, Status: "pending"})
			existing = &st.Hostnames[len(st.Hostnames)-1]
		} else if !existing.IsService() {
			return fmt.Errorf("%w (%s is a domain of the Worker %s)", ErrInUse, name, existing.App)
		}
		existing.Upstream, existing.UpstreamTLS, existing.TLSInsecure = upstream, tls, tls && in.TLSInsecure
		existing.Exposure, existing.Description, existing.ModifiedOn = exposure, strings.TrimSpace(in.Description), now
		existing.Process = in.Process
		h = *existing
		return nil
	})
	if err != nil {
		return store.Hostname{}, err
	}
	s.saveStatus(s.syncDNS(ctx, h))
	s.applyRoutes(ctx)
	var out store.Hostname
	s.Store.View(func(st store.State) {
		if x := st.FindHostname(name); x != nil {
			out = *x
		}
	})
	return out, nil
}

// Rule actions.
const (
	RuleRedirect = "redirect"
	RuleWorker   = "worker"
	RuleUpstream = "upstream"
)

// RuleInput describes a rule.
type RuleInput struct {
	Host        string `json:"host"`
	Path        string `json:"path"`
	Action      string `json:"action"`
	Target      string `json:"target"`
	Status      int    `json:"status"`
	KeepURI     bool   `json:"keep_uri"`
	TLSInsecure bool   `json:"tls_insecure"`
	Enabled     *bool  `json:"enabled"`
	Description string `json:"description"`
}

var pathRe = regexp.MustCompile(`^/[A-Za-z0-9/*._~%-]*$`)

// ServedHosts are the hostnames rules can apply to: each Worker's default
// domain, custom domains and services.
func (s *Service) ServedHosts() []string {
	var out []string
	s.Store.View(func(st store.State) { out = s.servedHosts(st) })
	return out
}

func (s *Service) servedHosts(st store.State) []string {
	var out []string
	for _, a := range st.Apps {
		if s.Domain != "" {
			out = append(out, a.Name+"."+s.Domain)
		}
	}
	for _, h := range st.Hostnames {
		out = append(out, h.Name)
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func (s *Service) checkRule(in RuleInput, st store.State) (store.Rule, error) {
	host, err := s.Normalize(in.Host)
	if err != nil {
		return store.Rule{}, err
	}
	if !slices.Contains(s.servedHosts(st), host) {
		return store.Rule{}, fmt.Errorf("%s isn't a hostname Homeflare serves: add it as a Worker's custom domain or a service first", host)
	}
	path := strings.TrimSpace(in.Path)
	if path == "" {
		path = "/*"
	}
	if !pathRe.MatchString(path) {
		return store.Rule{}, fmt.Errorf("the path must start with / and use letters, digits, / * . _ ~ %% or -, like /blog/*")
	}
	r := store.Rule{Host: host, Path: path, Action: in.Action, Description: strings.TrimSpace(in.Description), Enabled: in.Enabled == nil || *in.Enabled}
	target := strings.TrimSpace(in.Target)
	switch in.Action {
	case RuleRedirect:
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || strings.ContainsAny(target, " \"{}\\") {
			return store.Rule{}, errors.New("redirect to a full URL, like https://example.com/new")
		}
		if !slices.Contains([]int{301, 302, 307, 308}, in.Status) {
			return store.Rule{}, errors.New("the redirect status must be 301, 302, 307 or 308")
		}
		r.Target, r.Status, r.KeepURI = target, in.Status, in.KeepURI
	case RuleWorker:
		if st.FindApp(target) == nil {
			return store.Rule{}, fmt.Errorf("there's no Worker called %q", target)
		}
		r.Target = target
	case RuleUpstream:
		hp, tls, err := ParseUpstream(target)
		if err != nil {
			return store.Rule{}, err
		}
		r.Target, r.UpstreamTLS, r.TLSInsecure = hp, tls, tls && in.TLSInsecure
	default:
		return store.Rule{}, fmt.Errorf("the action must be %s, %s or %s", RuleRedirect, RuleWorker, RuleUpstream)
	}
	return r, nil
}

// Rules lists the rules in order.
func (s *Service) Rules() []store.Rule {
	var out []store.Rule
	s.Store.View(func(st store.State) { out = st.Rules })
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

// PutRule adds a rule at the end (id "") or replaces one, keeping its place.
func (s *Service) PutRule(ctx context.Context, id string, in RuleInput) (store.Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out store.Rule
	err := s.Store.Update(func(st *store.State) error {
		r, err := s.checkRule(in, *st)
		if err != nil {
			return err
		}
		if id == "" {
			r.ID, r.CreatedOn = auth.NewID(), s.Now()
			for _, x := range st.Rules {
				r.Order = max(r.Order, x.Order+1)
			}
			st.Rules = append(st.Rules, r)
			out = r
			return nil
		}
		for i := range st.Rules {
			if st.Rules[i].ID == id {
				r.ID, r.CreatedOn, r.Order = id, st.Rules[i].CreatedOn, st.Rules[i].Order
				st.Rules[i] = r
				out = r
				return nil
			}
		}
		return ErrNotFound
	})
	if err != nil {
		return store.Rule{}, err
	}
	s.applyRoutes(ctx)
	return out, nil
}

// DeleteRule removes a rule.
func (s *Service) DeleteRule(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.Store.Update(func(st *store.State) error {
		n := len(st.Rules)
		st.Rules = slices.DeleteFunc(st.Rules, func(r store.Rule) bool { return r.ID == id })
		if len(st.Rules) == n {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.applyRoutes(ctx)
	return nil
}

// MoveRule moves a rule one place earlier (up) or later.
func (s *Service) MoveRule(ctx context.Context, id string, up bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.Store.Update(func(st *store.State) error {
		list := st.Rules
		sort.SliceStable(list, func(i, j int) bool { return list[i].Order < list[j].Order })
		i := slices.IndexFunc(list, func(r store.Rule) bool { return r.ID == id })
		if i < 0 {
			return ErrNotFound
		}
		j := i + 1
		if up {
			j = i - 1
		}
		if j < 0 || j >= len(list) {
			return nil
		}
		list[i], list[j] = list[j], list[i]
		for k := range list {
			list[k].Order = k
		}
		st.Rules = list
		return nil
	})
	if err != nil {
		return err
	}
	s.applyRoutes(ctx)
	return nil
}
