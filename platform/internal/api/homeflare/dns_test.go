package homeflare

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/localdns"
)

func TestDomainsAndDNSRecords(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if r := e.json("GET", "/homeflare/v1/dns", tok, nil); !r.Success || !strings.Contains(string(r.Result), `"enabled":false`) {
		t.Fatalf("off: %s %+v", r.Result, r.Errors)
	}

	dir := t.TempDir()
	ldns := &localdns.Service{Dir: dir, Domain: "homeflare.test", Store: e.st,
		Networks: []localdns.Network{{Name: localdns.LAN, IP: "192.168.50.189", Port: 5300}, {Name: localdns.Tailnet, Port: 5301}}}
	e.deps.LocalDNS = ldns
	e.deps.Edge.LocalDNS = ldns
	conf := func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "homeflare.d", "lan.conf"))
		return string(b)
	}

	// An internal custom domain is answered on the LAN.
	if r := e.json("PUT", "/homeflare/v1/domains/jelly.example.com", tok, map[string]string{"app": "hello", "exposure": "internal"}); r.Status == 0 {
		t.Fatal("put domain")
	}

	if r := e.json("POST", "/homeflare/v1/dns/zones", tok, map[string]any{"name": "Home.Arpa.", "local": true}); !r.Success {
		t.Fatalf("add zone: %+v", r.Errors)
	}
	if r := e.json("POST", "/homeflare/v1/dns/zones", tok, map[string]any{"name": "home.arpa"}); r.Status != 400 {
		t.Fatalf("duplicate zone: %d", r.Status)
	}
	if r := e.json("POST", "/homeflare/v1/dns/zones", tok, map[string]any{"name": "homeflare.test"}); r.Status != 400 {
		t.Fatalf("own domain as zone: %d", r.Status)
	}
	r := e.json("POST", "/homeflare/v1/dns/zones/home.arpa/records", tok, map[string]any{"name": "nas", "type": "A", "value": "192.168.50.20"})
	if !r.Success {
		t.Fatalf("add record: %+v", r.Errors)
	}
	var rec struct{ ID, Name string }
	_ = json.Unmarshal(r.Result, &rec)
	if rec.Name != "nas.home.arpa" {
		t.Fatalf("relative name: %+v", rec)
	}
	if r := e.json("POST", "/homeflare/v1/dns/zones/home.arpa/records", tok, map[string]any{"name": "bad name", "type": "A", "value": "1.2.3.4"}); r.Status != 400 {
		t.Fatalf("bad name: %d", r.Status)
	}
	if r := e.json("POST", "/homeflare/v1/dns/zones/nope.arpa/records", tok, map[string]any{"name": "x", "type": "A", "value": "1.2.3.4"}); r.Status != 404 {
		t.Fatalf("unknown zone: %d", r.Status)
	}
	r = e.json("POST", "/homeflare/v1/dns/zones/home.arpa/records", tok, map[string]any{"name": "*.lab", "type": "A", "value": "@"})
	if !r.Success || !strings.Contains(string(r.Result), `"name":"*.lab.home.arpa"`) {
		t.Fatalf("relative wildcard: %s %+v", r.Result, r.Errors)
	}
	c := conf()
	for _, want := range []string{"nas[.]home[.]arpa", "template ANY ANY home.arpa {", "IN A homeflare.test {"} {
		if !strings.Contains(c, want) {
			t.Fatalf("lan.conf lacks %q:\n%s", want, c)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "homeflare.d", "tailnet.conf")); !os.IsNotExist(err) {
		t.Fatal("tailnet.conf without a Tailscale address")
	}

	if r := e.json("PUT", "/homeflare/v1/dns/zones/home.arpa/records/"+rec.ID, tok, map[string]any{"name": "nas", "type": "A", "value": "192.168.50.21"}); !r.Success || !strings.Contains(conf(), "192.168.50.21") {
		t.Fatalf("update record: %+v", r.Errors)
	}
	if r := e.json("GET", "/homeflare/v1/dns/zones/homeflare.test", tok, nil); !r.Success || !strings.Contains(string(r.Result), `"name":"*.homeflare.test"`) {
		t.Fatalf("own zone: %s", r.Result)
	}
	if r := e.json("GET", "/homeflare/v1/zones", tok, nil); !r.Success || !strings.Contains(string(r.Result), `"name":"home.arpa"`) || !strings.Contains(string(r.Result), `"builtin":true`) {
		t.Fatalf("zones: %s", r.Result)
	}
	if r := e.json("PUT", "/homeflare/v1/dns/settings", tok, map[string]any{"upstreams": []string{"9.9.9.9", "tls://1.1.1.1"}, "log_queries": true}); !r.Success || !strings.Contains(conf(), "forward . 9.9.9.9 tls://1.1.1.1") || !strings.Contains(conf(), "\tlog\n") {
		t.Fatalf("settings: %+v\n%s", r.Errors, conf())
	}
	if r := e.json("PUT", "/homeflare/v1/dns/settings", tok, map[string]any{"upstreams": []string{"dns.google"}}); r.Status != 400 {
		t.Fatalf("bad upstream: %d", r.Status)
	}
	if r := e.json("DELETE", "/homeflare/v1/dns/zones/home.arpa", tok, nil); !r.Success || strings.Contains(conf(), "home.arpa") {
		t.Fatalf("delete zone: %+v\n%s", r.Errors, conf())
	}
}
