package localdns

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

type countReload struct{ n int }

func (c *countReload) Reload(context.Context) error { c.n++; return nil }

func newSvc(t *testing.T) (*Service, *countReload) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := &countReload{}
	return &Service{
		Dir: t.TempDir(), Domain: "homeflare.1j.nz", Store: st, Reloader: r,
		Networks: []Network{{LAN, "192.168.50.189", 5300}, {Tailnet, "100.79.106.64", 5301}},
	}, r
}

func TestRender(t *testing.T) {
	s, _ := newSvc(t)
	set := store.DNSSettings{
		Zones: []store.DNSZone{{Name: "home.arpa", Local: true}},
		Records: []store.DNSRecord{
			{Zone: "home.arpa", Name: "nas.home.arpa", Type: "A", Value: "192.168.50.20"},
			{Zone: "home.arpa", Name: "*.lab.home.arpa", Type: "A", Value: "@"},
			{Zone: "homeflare.1j.nz", Name: "homeflare.1j.nz", Type: "TXT", Value: "hello world", Network: Tailnet},
		},
	}
	files := s.Render(set, []string{"jelly.example.com"})
	if !strings.Contains(files["Corefile"], "import /etc/coredns/homeflare.d/*.conf\nimport /etc/coredns/corefile.d/*.conf") {
		t.Fatalf("Corefile:\n%s", files["Corefile"])
	}
	lan, ts := files["homeflare.d/lan.conf"], files["homeflare.d/tailnet.conf"]
	for _, want := range []string{
		".:5300 {",
		"template IN A nas.home.arpa {\n\t\tmatch \"^nas[.]home[.]arpa[.]$\"\n\t\tanswer \"{{ .Name }} 60 IN A 192.168.50.20\"\n\t\tfallthrough",
		"template IN A lab.home.arpa {\n\t\tmatch \"^.+[.]lab[.]home[.]arpa[.]$\"\n\t\tanswer \"{{ .Name }} 60 IN A 192.168.50.189\"",
		"template IN A jelly.example.com {\n\t\tmatch \"^jelly[.]example[.]com[.]$\"\n\t\tanswer \"{{ .Name }} 60 IN A 192.168.50.189\"",
		"template ANY ANY home.arpa {\n\t\trcode NXDOMAIN",
		"template IN A homeflare.1j.nz {\n\t\tanswer \"{{ .Name }} 60 IN A 192.168.50.189\"\n\t}",
		"template ANY ANY use-application-dns.net",
		"forward . 1.1.1.1 1.0.0.1\n\tcache 300\n}",
	} {
		if !strings.Contains(lan, want) {
			t.Errorf("lan.conf lacks %q:\n%s", want, lan)
		}
	}
	if strings.Contains(lan, "TXT") || !strings.Contains(ts, `answer "{{ .Name }} 60 IN TXT \"hello world\""`) || !strings.Contains(ts, "IN A 100.79.106.64") {
		t.Errorf("tailnet.conf:\n%s", ts)
	}
	// Records come before the zone's NXDOMAIN, and that before the domain.
	if i, j, k := strings.Index(lan, "nas[.]"), strings.Index(lan, "ANY ANY home.arpa"), strings.Index(lan, "IN A homeflare.1j.nz {"); !(i < j && j < k) {
		t.Errorf("order: %d %d %d", i, j, k)
	}
	if strings.Count(lan, "{") != strings.Count(lan, "}") {
		t.Errorf("unbalanced braces")
	}
}

func TestWriteOnlyWhenChanged(t *testing.T) {
	s, r := newSvc(t)
	s.SetHosts(context.Background(), []string{"a.homeflare.1j.nz", "jelly.example.com", "jelly.example.com"})
	if r.n != 1 || len(s.Hosts()) != 1 {
		t.Fatalf("reloads %d hosts %v", r.n, s.Hosts())
	}
	s.SetHosts(context.Background(), []string{"jelly.example.com"})
	if r.n != 1 {
		t.Fatalf("rewrote unchanged files: %d", r.n)
	}
	// Without Tailscale, its file goes.
	s.Networks = s.Networks[:1]
	if err := s.Write(context.Background()); err != nil || r.n != 2 {
		t.Fatal(err, r.n)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "homeflare.d", "tailnet.conf")); !os.IsNotExist(err) {
		t.Fatal("tailnet.conf left behind")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "corefile.d")); err != nil {
		t.Fatal("no corefile.d")
	}
}

func TestValidate(t *testing.T) {
	ok := []store.DNSRecord{
		{Name: "NAS.home.arpa.", Type: "a", Value: "192.168.50.20"},
		{Name: "*.lab.home.arpa", Type: "A", Value: "@"},
		{Name: "x.home.arpa", Type: "AAAA", Value: "fd00::1"},
		{Name: "x.home.arpa", Type: "TXT", Value: "v=spf1 -all"},
	}
	for _, r := range ok {
		if err := ValidateRecord(&r); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
	bad := []store.DNSRecord{
		{Name: "bad name.home.arpa", Type: "A", Value: "1.2.3.4"},
		{Name: "x.home.arpa", Type: "A", Value: "fd00::1"},
		{Name: "x.home.arpa", Type: "AAAA", Value: "@"},
		{Name: "x.home.arpa", Type: "TXT", Value: `say "hi"`},
		{Name: "x.home.arpa", Type: "TXT", Value: "{{ .Name }}"},
		{Name: "x.home.arpa", Type: "CNAME", Value: "y.home.arpa"},
		{Name: "x.home.arpa", Type: "A", Value: "1.2.3.4", Network: "wan"},
	}
	for _, r := range bad {
		if err := ValidateRecord(&r); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	if got, err := ValidateUpstreams([]string{"1.1.1.1", " 9.9.9.9:53 ", "tls://1.1.1.1", ""}); err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	if _, err := ValidateUpstreams([]string{"dns.google"}); err == nil {
		t.Fatal("hostname upstream accepted")
	}
	if ZoneOf("*.lab.home.arpa", []string{"arpa", "home.arpa", "homeflare.1j.nz"}) != "home.arpa" || ZoneOf("x.org", []string{"home.arpa"}) != "" {
		t.Fatal("ZoneOf")
	}
}
