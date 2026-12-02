package edge

import (
	"context"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func TestParseUpstream(t *testing.T) {
	for _, c := range []struct {
		in, want string
		tls, bad bool
	}{
		{"host.containers.internal:8024", "host.containers.internal:8024", false, false},
		{"http://192.168.1.20:8080", "192.168.1.20:8080", false, false},
		{"https://nas.lan:5001", "nas.lan:5001", true, false},
		{"https://nas.lan", "nas.lan:443", true, false},
		{"Bazzite:80", "bazzite:80", false, false},
		{"bazzite", "bazzite:80", false, false},
		{"bazzite:99999", "", false, true},
		{"ftp://x:1", "", false, true},
		{"http://x:1/path", "", false, true},
		{"[::1]:80", "", false, true},
		{"x y:80", "", false, true},
	} {
		got, tls, err := ParseUpstream(c.in)
		if (err != nil) != c.bad || got != c.want || tls != c.tls {
			t.Errorf("ParseUpstream(%q) = %q, %v, %v", c.in, got, tls, err)
		}
	}
}

func TestServicesAndRules(t *testing.T) {
	s, p, d, _ := newService(t)
	ctx := context.Background()
	s.Store.Update(func(st *store.State) error {
		st.Apps = []store.App{{Name: "blog"}, {Name: "api"}}
		return nil
	})
	h, err := s.PutService(ctx, ServiceInput{Name: "jelly.example.com", Upstream: "host.containers.internal:8096", Description: "Jellyfin"})
	if err != nil || h.Upstream != "host.containers.internal:8096" || h.Exposure != Internal || h.App != "" {
		t.Fatalf("PutService = %+v, %v", h, err)
	}
	if rec := onlyRecord(t, d); rec.Type != "A" {
		t.Errorf("record = %+v", rec)
	}
	if len(p.routes) != 1 || !p.routes[0].Service || p.routes[0].Upstream != "host.containers.internal:8096" {
		t.Errorf("routes = %+v", p.routes)
	}
	// A Worker can't take a service's hostname, nor the other way round.
	if _, err := s.Put(ctx, "jelly.example.com", "blog", Internal, "manual"); err == nil {
		t.Error("Worker domain on a service hostname: want error")
	}
	s.Put(ctx, "www.example.com", "blog", Internal, "manual")
	if _, err := s.PutService(ctx, ServiceInput{Name: "www.example.com", Upstream: "x:80"}); err == nil {
		t.Error("service on a Worker's domain: want error")
	}
	if _, err := s.PutService(ctx, ServiceInput{Name: "api.homeflare.example.com", Upstream: "x:80"}); err == nil {
		t.Error("service on Homeflare's API hostname: want error")
	}

	// Rules: only for served hosts, in order, and they go with their host.
	if _, err := s.PutRule(ctx, "", RuleInput{Host: "nope.example.com", Action: RuleRedirect, Target: "https://x", Status: 301}); err == nil {
		t.Error("rule for an unknown host: want error")
	}
	r1, err := s.PutRule(ctx, "", RuleInput{Host: "www.example.com", Path: "/old/*", Action: RuleRedirect, Target: "https://www.example.com/new", Status: 308, KeepURI: true})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.PutRule(ctx, "", RuleInput{Host: "www.example.com", Path: "/api/*", Action: RuleWorker, Target: "api"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutRule(ctx, "", RuleInput{Host: "blog.homeflare.example.com", Path: "/media/*", Action: RuleUpstream, Target: "https://nas.lan:5001", TLSInsecure: true}); err != nil {
		t.Fatal(err)
	}
	if len(p.rules) != 3 || p.rules[0].Redirect != "https://www.example.com/new" || p.rules[1].Upstream != "homeflare-runtime-api:8080" || !p.rules[2].TLSInsecure {
		t.Fatalf("rules = %+v", p.rules)
	}
	if err := s.MoveRule(ctx, r2.ID, true); err != nil || p.rules[0].Path != "/api/*" {
		t.Errorf("after move: %+v, %v", p.rules, err)
	}
	off := false
	if _, err := s.PutRule(ctx, r1.ID, RuleInput{Host: "www.example.com", Path: "/old/*", Action: RuleRedirect, Target: "https://x.example.com", Status: 301, Enabled: &off}); err != nil || len(p.rules) != 2 {
		t.Errorf("disabled rule still applied: %+v, %v", p.rules, err)
	}
	for _, bad := range []RuleInput{
		{Host: "www.example.com", Path: "old", Action: RuleRedirect, Target: "https://x", Status: 301},
		{Host: "www.example.com", Action: RuleRedirect, Target: "x.example.com", Status: 301},
		{Host: "www.example.com", Action: RuleRedirect, Target: "https://x", Status: 200},
		{Host: "www.example.com", Action: RuleWorker, Target: "missing"},
		{Host: "www.example.com", Action: "rewrite", Target: "x"},
	} {
		if _, err := s.PutRule(ctx, "", bad); err == nil {
			t.Errorf("PutRule(%+v): want error", bad)
		}
	}
	if err := s.Delete(ctx, "www.example.com"); err != nil {
		t.Fatal(err)
	}
	if len(s.Rules()) != 1 {
		t.Errorf("rules after deleting their host: %+v", s.Rules())
	}
}
