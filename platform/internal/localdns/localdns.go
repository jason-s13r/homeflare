// Package localdns writes the configuration of Homeflare's resolver: a
// CoreDNS container on the host's network that answers Homeflare's names
// with this machine's address on the network each query came in on (the
// LAN, the tailnet), and forwards everything else.
//
// Files, in Dir (mounted into CoreDNS at /etc/coredns):
//
//	Corefile             imports the two directories below
//	homeflare.d/*.conf   one server per network, written by Homeflare
//	corefile.d/*.conf    the user's own server blocks, left alone
//
// The firewall forwards port 53 on each address to that network's port, so
// one CoreDNS serves both without binding the addresses themselves (it
// starts whether or not Tailscale is up).
package localdns

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Network is one network the resolver serves.
type Network struct {
	Name string // lan | tailnet
	IP   string // this machine's address there
	Port int    // CoreDNS's port for it (the firewall forwards 53 to it)
}

// Networks the resolver can serve.
const (
	LAN     = "lan"
	Tailnet = "tailnet"
)

// Reloader makes CoreDNS read its files again.
type Reloader interface {
	Reload(ctx context.Context) error
}

// Service keeps the files in step with Homeflare's hostnames and the DNS
// settings in the store.
type Service struct {
	Dir        string // as the platform sees it
	ConfDir    string // the same directory as CoreDNS sees it (default /etc/coredns)
	Domain     string // Homeflare's default domain: everything under it is answered
	Networks   []Network
	LookupHost string // where the platform reaches CoreDNS's ports (default host.containers.internal)
	Store      *store.Store
	Reloader   Reloader
	Log        *slog.Logger

	mu    sync.Mutex
	hosts []string // internal hostnames outside Domain
	last  error
}

// DefaultUpstreams are where other names go.
var DefaultUpstreams = []string{"1.1.1.1", "1.0.0.1"}

// SetHosts records the internal hostnames Homeflare serves (Worker custom
// domains and services) and rewrites the files.
func (s *Service) SetHosts(ctx context.Context, hosts []string) {
	var out []string
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSuffix(h, "."))
		if s.Domain != "" && (h == s.Domain || strings.HasSuffix(h, "."+s.Domain)) {
			continue // the domain's own answer covers it
		}
		if nameRe.MatchString(h) {
			out = append(out, h)
		}
	}
	sort.Strings(out)
	out = compactStrings(out)
	s.mu.Lock()
	s.hosts = out
	s.mu.Unlock()
	if err := s.Write(ctx); err != nil {
		s.Log.Warn("write DNS config", "err", err)
	}
}

// Hosts returns the internal hostnames answered besides the domain.
func (s *Service) Hosts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.hosts...)
}

// LastError reports the last failure to write or reload, if any.
func (s *Service) LastError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// Settings returns the stored settings with defaults filled in.
func (s *Service) Settings() store.DNSSettings {
	var out store.DNSSettings
	s.Store.View(func(st store.State) {
		if st.DNS != nil {
			out = *st.DNS
			out.Records = append([]store.DNSRecord(nil), st.DNS.Records...)
			out.Upstreams = append([]string(nil), st.DNS.Upstreams...)
		}
	})
	if len(out.Upstreams) == 0 {
		out.Upstreams = append([]string(nil), DefaultUpstreams...)
	}
	return out
}

// Write renders the files and, when they changed, reloads CoreDNS.
func (s *Service) Write(ctx context.Context) error {
	s.mu.Lock()
	hosts := append([]string(nil), s.hosts...)
	s.mu.Unlock()
	files := s.Render(s.Settings(), hosts)
	changed, err := writeFiles(s.Dir, files)
	if err == nil && changed && s.Reloader != nil {
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err = s.Reloader.Reload(rctx)
		cancel()
	}
	s.mu.Lock()
	s.last = err
	s.mu.Unlock()
	return err
}

// Render returns the files Homeflare owns, by path relative to Dir.
func (s *Service) Render(set store.DNSSettings, hosts []string) map[string]string {
	conf := s.ConfDir
	if conf == "" {
		conf = "/etc/coredns"
	}
	files := map[string]string{
		"Corefile": fmt.Sprintf(`# Homeflare's resolver. Homeflare writes this file and homeflare.d/.
# Your own server blocks go in corefile.d/*.conf; after changing them:
#   systemctl --user reload homeflare-dns
import %[1]s/homeflare.d/*.conf
import %[1]s/corefile.d/*.conf
`, conf),
	}
	for _, n := range s.Networks {
		if n.IP == "" || n.Port == 0 {
			continue
		}
		files["homeflare.d/"+n.Name+".conf"] = s.server(n, set, hosts)
	}
	return files
}

func (s *Service) server(n Network, set store.DNSSettings, hosts []string) string {
	var b strings.Builder
	title := map[string]string{LAN: "the LAN", Tailnet: "the tailnet"}[n.Name]
	if title == "" {
		title = n.Name
	}
	fmt.Fprintf(&b, "# Written by Homeflare: %s (%s:53, forwarded here by the firewall).\n", title, n.IP)
	fmt.Fprintf(&b, "# Changes are replaced: edit records in the Dashboard, or add a file to corefile.d/.\n")
	fmt.Fprintf(&b, ".:%d {\n\terrors\n", n.Port)
	if set.LogQueries {
		b.WriteString("\tlog\n")
	}

	// Your records first, then hostnames Homeflare serves, then the domain:
	// the first template that matches answers.
	for _, r := range set.Records {
		if r.Network != "" && r.Network != n.Name {
			continue
		}
		value := r.Value
		if value == "@" {
			value = n.IP
			if r.Type == "AAAA" {
				continue // Homeflare's addresses are IPv4
			}
		}
		ttl := r.TTL
		if ttl <= 0 {
			ttl = 60
		}
		zone, match := zoneMatch(r.Name)
		fmt.Fprintf(&b, "\t# %s %s %s", r.Name, r.Type, r.Value)
		if r.Comment != "" {
			fmt.Fprintf(&b, " (%s)", oneLine(r.Comment))
		}
		b.WriteString("\n")
		answer := fmt.Sprintf("{{ .Name }} %d IN %s %s", ttl, r.Type, value)
		if r.Type == "TXT" {
			answer = fmt.Sprintf(`{{ .Name }} %d IN TXT \"%s\"`, ttl, value)
		}
		fmt.Fprintf(&b, "\ttemplate IN %s %s {\n\t\tmatch \"%s\"\n\t\tanswer \"%s\"\n\t\tfallthrough\n\t}\n", r.Type, zone, match, answer)
	}
	for _, h := range hosts {
		zone, match := zoneMatch(h)
		fmt.Fprintf(&b, "\ttemplate IN A %s {\n\t\tmatch \"%s\"\n\t\tanswer \"{{ .Name }} 60 IN A %s\"\n\t\tfallthrough\n\t}\n", zone, match, n.IP)
		fmt.Fprintf(&b, "\ttemplate IN AAAA %s {\n\t\tmatch \"%s\"\n\t\trcode NOERROR\n\t\tfallthrough\n\t}\n", zone, match)
	}
	for _, z := range set.Zones {
		if z.Local {
			fmt.Fprintf(&b, "\t# %s exists only here: other names in it don't exist\n", z.Name)
			fmt.Fprintf(&b, "\ttemplate ANY ANY %s {\n\t\trcode NXDOMAIN\n\t}\n", z.Name)
		}
	}
	if s.Domain != "" {
		fmt.Fprintf(&b, "\t# %s and everything under it\n", s.Domain)
		fmt.Fprintf(&b, "\ttemplate IN A %s {\n\t\tanswer \"{{ .Name }} 60 IN A %s\"\n\t}\n", s.Domain, n.IP)
		fmt.Fprintf(&b, "\ttemplate IN AAAA %s {\n\t\trcode NOERROR\n\t}\n", s.Domain)
	}
	b.WriteString(`	# Tells Firefox not to switch on DNS-over-HTTPS, which would bypass
	# this server and miss the answers above.
	template ANY ANY use-application-dns.net {
		rcode NXDOMAIN
	}
`)
	ups := set.Upstreams
	if len(ups) == 0 {
		ups = DefaultUpstreams
	}
	fmt.Fprintf(&b, "\tforward . %s\n\tcache 300\n}\n", strings.Join(ups, " "))
	return b.String()
}

// zoneMatch turns a record name ("nas.home.arpa" or "*.home.arpa") into a
// template zone and a regexp for exactly that name, or anything under it.
func zoneMatch(name string) (zone, match string) {
	wild := strings.HasPrefix(name, "*.")
	zone = strings.TrimPrefix(name, "*.")
	esc := strings.ReplaceAll(zone, ".", "[.]")
	if wild {
		return zone, "^.+[.]" + esc + "[.]$"
	}
	return zone, "^" + esc + "[.]$"
}

func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == '{' || r == '}' || r == '"' || r == '\\' {
			return ' '
		}
		return r
	}, s)
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

func compactStrings(in []string) []string {
	out := in[:0]
	for i, s := range in {
		if i == 0 || s != in[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// writeFiles writes each file whose content differs, atomically, and
// removes generated network files that are no longer rendered.
func writeFiles(dir string, files map[string]string) (bool, error) {
	changed := false
	for _, sub := range []string{"homeflare.d", "corefile.d"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return false, err
		}
	}
	for rel, content := range files {
		path := filepath.Join(dir, rel)
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, []byte(content)) {
			continue
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
			return changed, err
		}
		if err := os.Rename(tmp, path); err != nil {
			return changed, err
		}
		changed = true
	}
	old, _ := filepath.Glob(filepath.Join(dir, "homeflare.d", "*.conf"))
	for _, path := range old {
		rel, _ := filepath.Rel(dir, path)
		if _, ok := files[rel]; !ok {
			_ = os.Remove(path)
			changed = true
		}
	}
	return changed, nil
}

var (
	nameRe  = regexp.MustCompile(`^(\*\.)?([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	txtRe   = regexp.MustCompile(`^[\x20-\x7e]{1,255}$`)
	upstrRe = regexp.MustCompile(`^(tls://)?[0-9a-fA-F.:\[\]]+(:[0-9]{1,5})?$`)
)

// ZoneOf returns the zone name belongs to: the longest of zones (and the
// default domain) that is name or a parent of it, or "".
func ZoneOf(name string, zones []string) string {
	name = strings.TrimPrefix(name, "*.")
	best := ""
	for _, z := range zones {
		if (name == z || strings.HasSuffix(name, "."+z)) && len(z) > len(best) {
			best = z
		}
	}
	return best
}

// ValidateZone checks and normalizes a zone name.
func ValidateZone(z *store.DNSZone) error {
	z.Name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(z.Name), "."))
	if strings.HasPrefix(z.Name, "*.") || !nameRe.MatchString(z.Name) || len(z.Name) > 253 {
		return fmt.Errorf("%q isn't a domain name", z.Name)
	}
	z.Comment = oneLine(strings.TrimSpace(z.Comment))
	return nil
}

// ValidateRecord checks and normalizes a record.
func ValidateRecord(r *store.DNSRecord) error {
	r.Name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.Name), "."))
	r.Type = strings.ToUpper(strings.TrimSpace(r.Type))
	r.Value = strings.TrimSpace(r.Value)
	if !nameRe.MatchString(r.Name) || len(r.Name) > 253 {
		return fmt.Errorf("%q isn't a domain name (like nas.home.arpa, or *.home.arpa for everything under it)", r.Name)
	}
	switch r.Network {
	case "", LAN, Tailnet:
	default:
		return fmt.Errorf("network must be empty (all), %q or %q", LAN, Tailnet)
	}
	if r.TTL < 0 || r.TTL > 86400 {
		return errors.New("TTL must be between 1 and 86400 seconds")
	}
	switch r.Type {
	case "A", "AAAA":
		if r.Value == "@" {
			if r.Type == "AAAA" {
				return errors.New("@ (this machine) is for A records")
			}
			return nil
		}
		ip, err := netip.ParseAddr(r.Value)
		if err != nil || (r.Type == "A") != ip.Is4() {
			return fmt.Errorf("%q isn't an IPv%s address", r.Value, map[bool]string{true: "4", false: "6"}[r.Type == "A"])
		}
		r.Value = ip.String()
	case "TXT":
		if !txtRe.MatchString(r.Value) || strings.ContainsAny(r.Value, `"\{}`) {
			return errors.New("TXT values are up to 255 printable characters, without quotes, backslashes or braces")
		}
	default:
		return errors.New("type must be A, AAAA or TXT")
	}
	r.Comment = oneLine(strings.TrimSpace(r.Comment))
	return nil
}

// ValidateUpstreams checks resolver addresses: an IP, optionally with a
// port, or tls:// for DNS over TLS.
func ValidateUpstreams(list []string) ([]string, error) {
	var out []string
	for _, u := range list {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		host := strings.TrimPrefix(u, "tls://")
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err != nil || !upstrRe.MatchString(u) {
			return nil, fmt.Errorf("%q isn't a resolver address (an IP, optionally with :port, or tls://IP)", u)
		}
		out = append(out, u)
	}
	if len(out) > 8 {
		return nil, errors.New("at most 8 upstream resolvers")
	}
	return out, nil
}

// Answer is the result of asking one network's server about a name.
type Answer struct {
	Network string   `json:"network"`
	Server  string   `json:"server"`
	Answers []string `json:"answers"`
	Error   string   `json:"error,omitempty"`
	Ms      float64  `json:"ms"`
}

// Lookup asks each network's server for name, the way a device on that
// network would (through the port the firewall forwards 53 to).
func (s *Service) Lookup(ctx context.Context, name, typ string) []Answer {
	host := s.LookupHost
	if host == "" {
		host = "host.containers.internal"
	}
	var out []Answer
	for _, n := range s.Networks {
		if n.IP == "" || n.Port == 0 {
			continue
		}
		addr := net.JoinHostPort(host, strconv.Itoa(n.Port))
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}}
		a := Answer{Network: n.Name, Server: fmt.Sprintf("%s:53 (port %d)", n.IP, n.Port), Answers: []string{}}
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		start := time.Now()
		var err error
		switch typ {
		case "TXT":
			a.Answers, err = r.LookupTXT(c, name)
		case "AAAA":
			var ips []net.IP
			ips, err = r.LookupIP(c, "ip6", name)
			for _, ip := range ips {
				a.Answers = append(a.Answers, ip.String())
			}
		default:
			var ips []net.IP
			ips, err = r.LookupIP(c, "ip4", name)
			for _, ip := range ips {
				a.Answers = append(a.Answers, ip.String())
			}
		}
		cancel()
		a.Ms = float64(time.Since(start).Microseconds()) / 1000
		var dnsErr *net.DNSError
		switch {
		case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
			a.Error = "no such name, or no records of this type"
		case err != nil:
			a.Error = err.Error()
		}
		if a.Answers == nil {
			a.Answers = []string{}
		}
		out = append(out, a)
	}
	return out
}
