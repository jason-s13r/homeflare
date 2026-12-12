package edge

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/dns"
	"github.com/jason-s13r/homeflare/platform/internal/providers/proxy"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

type fakeProxy struct {
	routes []proxy.Route
	rules  []proxy.Rule
	err    error
}

func (f *fakeProxy) Apply(_ context.Context, r []proxy.Route, rules []proxy.Rule) error {
	f.routes, f.rules = r, rules
	return f.err
}

type fakeDNS struct {
	records map[string]dns.Record
	n       int
}

func (f *fakeDNS) Upsert(_ context.Context, rec dns.Record, prev *dns.Ref) (dns.Ref, error) {
	if prev != nil {
		delete(f.records, prev.ID)
	}
	f.n++
	id := rec.Name + "#" + string(rune('0'+f.n))
	f.records[id] = rec
	return dns.Ref{ZoneID: "z", ZoneName: "example.com", ID: id}, nil
}
func (f *fakeDNS) Delete(_ context.Context, ref dns.Ref) error { delete(f.records, ref.ID); return nil }

type fakeIngress struct{ hosts []string }

func (f *fakeIngress) Target() (string, string, bool) { return "CNAME", "tun.cfargotunnel.com", true }
func (f *fakeIngress) SetHostnames(_ context.Context, h []string) error {
	f.hosts = h
	return nil
}

func newService(t *testing.T) (*Service, *fakeProxy, *fakeDNS, *fakeIngress) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, d, in := &fakeProxy{}, &fakeDNS{records: map[string]dns.Record{}}, &fakeIngress{}
	return &Service{
		Store: st, Proxy: p, DNS: d, Ingress: in, Domain: "homeflare.example.com", EdgeIP: "192.168.1.10",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now,
	}, p, d, in
}

func onlyRecord(t *testing.T, d *fakeDNS) dns.Record {
	t.Helper()
	if len(d.records) != 1 {
		t.Fatalf("records = %+v", d.records)
	}
	for _, r := range d.records {
		return r
	}
	return dns.Record{}
}

func TestInternalThenPublicThenDelete(t *testing.T) {
	s, p, d, in := newService(t)
	ctx := context.Background()

	h, err := s.Put(ctx, "Tessera.Example.com.", "tessera", "", "manual")
	if err != nil || h.Name != "tessera.example.com" || h.Exposure != Internal || h.Status != "active" {
		t.Fatalf("put: %+v %v", h, err)
	}
	if r := onlyRecord(t, d); r.Type != "A" || r.Content != "192.168.1.10" || r.Proxied {
		t.Fatalf("internal record: %+v", r)
	}
	if len(p.routes) != 1 || p.routes[0].Upstream != "homeflare-runtime-tessera:8080" || p.routes[0].Public {
		t.Fatalf("routes: %+v", p.routes)
	}

	h, err = s.Put(ctx, "tessera.example.com", "tessera", Public, "manual")
	if err != nil || h.Exposure != Public {
		t.Fatalf("public: %+v %v", h, err)
	}
	if r := onlyRecord(t, d); r.Type != "CNAME" || r.Content != "tun.cfargotunnel.com" || !r.Proxied {
		t.Fatalf("public record: %+v", r)
	}
	if !p.routes[0].Public || len(in.hosts) != 1 || in.hosts[0] != "tessera.example.com" {
		t.Fatalf("public routes: %+v %+v", p.routes, in.hosts)
	}

	if err := s.Delete(ctx, "tessera.example.com"); err != nil {
		t.Fatal(err)
	}
	if len(d.records) != 0 || len(p.routes) != 0 || len(in.hosts) != 0 {
		t.Fatalf("after delete: %+v %+v %+v", d.records, p.routes, in.hosts)
	}
	if err := s.Delete(ctx, "tessera.example.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestValidation(t *testing.T) {
	s, _, _, _ := newService(t)
	ctx := context.Background()
	for _, name := range []string{"", "localhost", "a b.com", "dash.homeflare.example.com", "homeflare.example.com", "*.example.com"} {
		if _, err := s.Put(ctx, name, "x", "", "manual"); !errors.Is(err, ErrInvalid) {
			t.Errorf("Put(%q) err = %v", name, err)
		}
	}
	if _, err := s.Put(ctx, "a.example.com", "x", "sideways", "manual"); err == nil {
		t.Error("bad exposure accepted")
	}
	if _, err := s.Put(ctx, "a.example.com", "one", "", "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, "a.example.com", "two", "", "manual"); !errors.Is(err, ErrInUse) {
		t.Errorf("reuse err = %v", err)
	}
}

func TestWithoutDNSOrTunnel(t *testing.T) {
	s, _, _, _ := newService(t)
	s.DNS, s.Ingress = nil, nil
	h, err := s.Put(context.Background(), "a.example.com", "x", "", "manual")
	if err != nil || h.Status != "active" || !strings.Contains(h.Note, "DNS isn't managed") {
		t.Fatalf("%+v %v", h, err)
	}
	if _, err := s.Put(context.Background(), "a.example.com", "x", Public, "manual"); !errors.Is(err, ErrNoTunnel) {
		t.Fatalf("public without tunnel: %v", err)
	}
}

func TestProxyFailureMarksAndRecovers(t *testing.T) {
	s, p, _, _ := newService(t)
	p.err = errors.New("reload failed")
	h, _ := s.Put(context.Background(), "a.example.com", "x", "", "manual")
	if h.Status != "error" || !strings.Contains(h.Error, "reload failed") {
		t.Fatalf("%+v", h)
	}
	p.err = nil
	s.Apply(context.Background())
	if got := s.List("x"); got[0].Status != "active" {
		t.Fatalf("not recovered: %+v", got[0])
	}
}

func TestFromRoutes(t *testing.T) {
	s, p, _, _ := newService(t)
	warnings := s.FromRoutes(context.Background(), "palm", []wrangler.Route{
		{Pattern: "1j.example.com", CustomDomain: true},
		{Pattern: "palm.example.com/*", ZoneName: "example.com"},
		{Pattern: "api.example.com/v1/*"},
		{Pattern: "*.example.com/*"},
	})
	if len(p.routes) != 2 {
		t.Fatalf("routes: %+v", p.routes)
	}
	if len(warnings) != 2 || !strings.Contains(warnings[0], "path routes") || !strings.Contains(warnings[1], "wildcard") {
		t.Fatalf("warnings: %q", warnings)
	}
	// Re-deploying keeps the exposure someone set by hand.
	if _, err := s.Put(context.Background(), "1j.example.com", "palm", Public, "manual"); err != nil {
		t.Fatal(err)
	}
	s.FromRoutes(context.Background(), "palm", []wrangler.Route{{Pattern: "1j.example.com", CustomDomain: true}})
	for _, h := range s.List("palm") {
		if h.Name == "1j.example.com" && (h.Exposure != Public || h.Source != "manual") {
			t.Fatalf("redeploy changed it: %+v", h)
		}
	}
}

func TestLevelsBelow(t *testing.T) {
	cases := map[[2]string]int{
		{"tessera.example.com", "example.com"}:     1,
		{"tessera.lab.example.com", "example.com"}: 2,
		{"a.b.c.example.com.", "example.com"}:      3,
		{"example.com", "example.com"}:             0,
		{"other.org", "example.com"}:               0,
	}
	for in, want := range cases {
		if got := levelsBelow(in[0], in[1]); got != want {
			t.Errorf("levelsBelow(%q, %q) = %d, want %d", in[0], in[1], got, want)
		}
	}
}

func TestDeepPublicNameWarns(t *testing.T) {
	s, _, _, _ := newService(t)
	ctx := context.Background()
	h, err := s.Put(ctx, "tessera.lab.example.com", "tessera", Public, "manual")
	if err != nil || h.Status != "active" || !strings.Contains(h.Warning, "Universal SSL") {
		t.Fatalf("deep public: %+v %v", h, err)
	}
	// Internal names use Homeflare's own certificate, so depth doesn't matter.
	h, err = s.Put(ctx, "tessera.lab.example.com", "tessera", Internal, "manual")
	if err != nil || h.Warning != "" {
		t.Fatalf("deep internal: %+v %v", h, err)
	}
	h, err = s.Put(ctx, "tessera.example.com", "tessera", Public, "manual")
	if err != nil || h.Warning != "" {
		t.Fatalf("shallow public: %+v %v", h, err)
	}
}

func TestWebhookHostname(t *testing.T) {
	s, p, d, in := newService(t)
	s.Platform = "localhost:8787"
	ctx := context.Background()

	if _, err := s.SetWebhooks(ctx, "", true); err == nil {
		t.Fatal("enable without a hostname: want error")
	}
	w, err := s.SetWebhooks(ctx, "Hooks.Example.com", true)
	if err != nil || !w.Enabled || w.Host.Name != "hooks.example.com" || w.Host.Status != "active" {
		t.Fatalf("enable = %+v, %v", w, err)
	}
	if rec := onlyRecord(t, d); rec.Type != "CNAME" || !rec.Proxied {
		t.Errorf("record = %+v", rec)
	}
	if len(in.hosts) != 1 || in.hosts[0] != "hooks.example.com" {
		t.Errorf("tunnel = %v", in.hosts)
	}
	if len(p.routes) != 1 || p.routes[0].Upstream != "localhost:8787" || p.routes[0].Paths[0] != WebhookPath || p.routes[0].Methods[0] != "POST" {
		t.Errorf("routes = %+v", p.routes)
	}
	// A Worker can't take the name.
	if _, err := s.Put(ctx, "hooks.example.com", "hello", Public, "manual"); err == nil {
		t.Error("Worker domain on the webhook hostname: want error")
	}
	// Off removes the record, route and tunnel hostname but keeps the name.
	w, err = s.SetWebhooks(ctx, "", false)
	if err != nil || w.Enabled || w.Host.Name != "hooks.example.com" {
		t.Fatalf("disable = %+v, %v", w, err)
	}
	if len(d.records) != 0 || len(p.routes) != 0 || len(in.hosts) != 0 {
		t.Errorf("after disable: records %v routes %v tunnel %v", d.records, p.routes, in.hosts)
	}
	// Back on, under the remembered name.
	if w, err = s.SetWebhooks(ctx, "", true); err != nil || w.Host.Name != "hooks.example.com" || len(d.records) != 1 {
		t.Fatalf("re-enable = %+v, %v", w, err)
	}
	// Without a tunnel it can't be turned on.
	s.Ingress = nil
	if _, err := s.SetWebhooks(ctx, "other.example.com", true); err == nil {
		t.Error("enable without a tunnel: want error")
	}
}

func TestArchivedAppDomainsOffline(t *testing.T) {
	s, p, _, in := newService(t)
	ctx := context.Background()
	s.Store.Update(func(st *store.State) error {
		st.Apps = []store.App{{Name: "hello"}}
		return nil
	})
	if _, err := s.Put(ctx, "www.example.com", "hello", Public, "manual"); err != nil {
		t.Fatal(err)
	}
	if len(p.routes) != 1 || len(in.hosts) != 1 {
		t.Fatalf("before: routes %v tunnel %v", p.routes, in.hosts)
	}
	s.Store.Update(func(st *store.State) error {
		st.FindApp("hello").Archived = true
		return nil
	})
	s.Apply(ctx)
	if len(p.routes) != 0 || len(in.hosts) != 0 || len(s.List("hello")) != 1 {
		t.Errorf("archived: routes %v tunnel %v listed %d", p.routes, in.hosts, len(s.List("hello")))
	}
}

// A Worker without a default domain whose custom domain is that same name
// is served there, not refused by the default domain's rule.
func TestDefaultDomainRuleSkipsOwnHostname(t *testing.T) {
	s := &Service{Domain: "hf.example"}
	st := store.State{
		Apps:      []store.App{{Name: "git", NoDefaultDomain: true}, {Name: "off", NoDefaultDomain: true}},
		Hostnames: []store.Hostname{{Name: "git.hf.example", App: "git"}},
	}
	rules := s.defaultDomainRules(st)
	if len(rules) != 1 || rules[0].Host != "off.hf.example" {
		t.Fatalf("rules: %+v", rules)
	}
}

// Internal names one level below the domain rely on the *.<domain> record:
// none of their own, and old ones are deleted (going public adds one).
func TestWildcardCoveredName(t *testing.T) {
	s, _, d, _ := newService(t)
	ctx := context.Background()
	h, err := s.Put(ctx, "arx.homeflare.example.com", "tessera", "", "manual")
	if err != nil || h.Status != "active" || h.DNSRecordID != "" || len(d.records) != 0 {
		t.Fatalf("covered: %+v %v %+v", h, err, d.records)
	}
	// Two levels below isn't covered by the wildcard.
	if _, err := s.Put(ctx, "a.b.homeflare.example.com", "tessera", "", "manual"); err != nil || len(d.records) != 1 {
		t.Fatalf("deeper: %v %+v", err, d.records)
	}
	if h, _ = s.Put(ctx, "arx.homeflare.example.com", "tessera", Public, "manual"); h.DNSRecordID == "" || len(d.records) != 2 {
		t.Fatalf("public: %+v %+v", h, d.records)
	}
	// A record made before: Apply deletes it.
	d.records["old"] = dns.Record{Name: "old.homeflare.example.com"}
	_ = s.Store.Update(func(st *store.State) error {
		st.Hostnames = append(st.Hostnames, store.Hostname{Name: "old.homeflare.example.com", App: "tessera", Exposure: Internal, DNSRecordID: "old", ZoneID: "z"})
		return nil
	})
	s.Apply(ctx)
	if _, ok := d.records["old"]; ok {
		t.Fatal("old record kept")
	}
	s.Store.View(func(st store.State) {
		if x := st.FindHostname("old.homeflare.example.com"); x.DNSRecordID != "" {
			t.Fatalf("old hostname: %+v", x)
		}
	})
}
