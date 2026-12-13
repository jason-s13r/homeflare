package homeflare

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/localdns"
	dnscf "github.com/jason-s13r/homeflare/platform/internal/providers/dns/cloudflare"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Domains and DNS: the zones Homeflare's resolver answers for, their
// records, and the resolver's settings.

func registerDNS(mux *http.ServeMux, d *api.Deps, h *handlers) {
	a := func(f func(http.ResponseWriter, *http.Request, auth.Principal)) http.HandlerFunc {
		return d.RequireRW(auth.DNSRead, auth.DNSEdit, f)
	}
	mux.HandleFunc("GET "+prefix+"/zones", a(h.listZones))
	mux.HandleFunc("GET "+prefix+"/dns", a(h.getDNS))
	mux.HandleFunc("PUT "+prefix+"/dns/settings", a(h.putDNSSettings))
	mux.HandleFunc("GET "+prefix+"/dns/lookup", a(h.dnsLookup))
	mux.HandleFunc("POST "+prefix+"/dns/zones", a(h.putZone))
	mux.HandleFunc("GET "+prefix+"/dns/zones/{zone}", a(h.getZone))
	mux.HandleFunc("PUT "+prefix+"/dns/zones/{zone}", a(h.putZone))
	mux.HandleFunc("DELETE "+prefix+"/dns/zones/{zone}", a(h.deleteZone))
	mux.HandleFunc("POST "+prefix+"/dns/zones/{zone}/records", a(h.putRecord))
	mux.HandleFunc("PUT "+prefix+"/dns/zones/{zone}/records/{id}", a(h.putRecord))
	mux.HandleFunc("DELETE "+prefix+"/dns/zones/{zone}/records/{id}", a(h.deleteRecord))
}

func (h *handlers) localDNS(w http.ResponseWriter) *localdns.Service {
	if h.d.LocalDNS == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported,
			"Homeflare's resolver is off: set HOMEFLARE_DNS=on in homeflare.env and run install.sh again")
	}
	return h.d.LocalDNS
}

type zoneInfo struct {
	store.DNSZone
	Builtin   bool `json:"builtin,omitempty"` // Homeflare's own domain
	Records   int  `json:"records"`
	Generated int  `json:"generated"`
}

// generatedRecord is an answer Homeflare gives on its own.
type generatedRecord struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Value  string `json:"value"`
	Source string `json:"source"` // what it's for
	Link   string `json:"link,omitempty"`
}

func (h *handlers) zones(set store.DNSSettings) []zoneInfo {
	domain := h.d.Config.Domain
	gen := h.generated(set)
	out := []zoneInfo{}
	if domain != "" {
		out = append(out, zoneInfo{DNSZone: store.DNSZone{Name: domain}, Builtin: true})
	}
	for _, z := range set.Zones {
		out = append(out, zoneInfo{DNSZone: z})
	}
	for i := range out {
		for _, r := range set.Records {
			if r.Zone == out[i].Name {
				out[i].Records++
			}
		}
		out[i].Generated = len(gen[out[i].Name])
	}
	return out
}

func (h *handlers) zoneNames(set store.DNSSettings) []string {
	names := []string{}
	if h.d.Config.Domain != "" {
		names = append(names, h.d.Config.Domain)
	}
	for _, z := range set.Zones {
		names = append(names, z.Name)
	}
	return names
}

// generated lists Homeflare's own answers by zone ("" for names outside
// every zone).
func (h *handlers) generated(set store.DNSSettings) map[string][]generatedRecord {
	domain := h.d.Config.Domain
	zones := h.zoneNames(set)
	out := map[string][]generatedRecord{}
	add := func(r generatedRecord) {
		z := localdns.ZoneOf(r.Name, zones)
		out[z] = append(out[z], r)
	}
	if domain != "" {
		add(generatedRecord{Name: "*." + domain, Type: "A", Value: "@", Source: "Workers, services and anything else under " + domain})
		add(generatedRecord{Name: domain, Type: "A", Value: "@", Source: "Homeflare"})
		add(generatedRecord{Name: "dash." + domain, Type: "A", Value: "@", Source: "Dashboard", Link: "/"})
		add(generatedRecord{Name: "api." + domain, Type: "A", Value: "@", Source: "API"})
	}
	h.d.Store.View(func(st store.State) {
		if domain != "" {
			for _, a := range st.Apps {
				if !a.Archived {
					add(generatedRecord{Name: a.Name + "." + domain, Type: "A", Value: "@", Source: "Worker " + a.Name, Link: "/workers/" + a.Name})
				}
			}
		}
		for _, hn := range st.Hostnames {
			if hn.Exposure == "public" {
				continue // public names resolve through Cloudflare
			}
			if a := st.FindApp(hn.App); !hn.IsService() && a != nil && a.Archived {
				continue
			}
			r := generatedRecord{Name: hn.Name, Type: "A", Value: "@"}
			if hn.IsService() {
				r.Source, r.Link = "Service → "+hn.Upstream, "/services/"+hn.Name
			} else {
				r.Source, r.Link = "Worker "+hn.App+" (custom domain)", "/workers/"+hn.App+"?tab=domains"
			}
			add(r)
		}
	})
	for z := range out {
		// The zone itself, then everything under it, then each name.
		rank := func(r generatedRecord) string {
			switch r.Name {
			case z:
				return "0"
			case "*." + z:
				return "1"
			}
			return "2" + r.Name
		}
		sort.SliceStable(out[z], func(i, j int) bool { return rank(out[z][i]) < rank(out[z][j]) })
		seen := map[string]bool{}
		out[z] = slices.DeleteFunc(out[z], func(r generatedRecord) bool {
			dup := seen[r.Name]
			seen[r.Name] = true
			return dup
		})
	}
	return out
}

func (h *handlers) getDNS(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.d.LocalDNS == nil {
		api.OK(w, http.StatusOK, map[string]any{"enabled": false, "domain": h.d.Config.Domain})
		return
	}
	s := h.d.LocalDNS
	set := s.Settings()
	nets := []map[string]any{}
	for _, n := range s.Networks {
		nets = append(nets, map[string]any{"name": n.Name, "ip": n.IP, "port": n.Port, "on": n.IP != "" && n.Port > 0})
	}
	out := map[string]any{
		"enabled":     true,
		"domain":      h.d.Config.Domain,
		"networks":    nets,
		"upstreams":   set.Upstreams,
		"log_queries": set.LogQueries,
		"zones":       h.zones(set),
		"outside":     h.generated(set)[""],
	}
	if err := s.LastError(); err != nil {
		out["error"] = err.Error()
	}
	if out["outside"] == nil {
		out["outside"] = []generatedRecord{}
	}
	api.OK(w, http.StatusOK, out)
}

func (h *handlers) putDNSSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	s := h.localDNS(w)
	if s == nil {
		return
	}
	var in struct {
		Upstreams  []string `json:"upstreams"`
		LogQueries bool     `json:"log_queries"`
	}
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	ups, err := localdns.ValidateUpstreams(in.Upstreams)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	h.updateDNS(w, r, func(set *store.DNSSettings) error {
		set.Upstreams, set.LogQueries = ups, in.LogQueries
		return nil
	}, nil)
}

// updateDNS changes the stored settings, rewrites CoreDNS's files and
// answers with result (or the resolver's state).
func (h *handlers) updateDNS(w http.ResponseWriter, r *http.Request, change func(*store.DNSSettings) error, result any) {
	err := h.d.Store.Update(func(st *store.State) error {
		if st.DNS == nil {
			st.DNS = &store.DNSSettings{}
		}
		return change(st.DNS)
	})
	if err != nil {
		code := http.StatusBadRequest
		if strings.HasPrefix(err.Error(), "not found:") {
			code = http.StatusNotFound
		}
		api.Fail(w, code, api.CodeInvalidRequest, strings.TrimPrefix(err.Error(), "not found: "))
		return
	}
	if err := h.d.LocalDNS.Write(r.Context()); err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, "saved, but CoreDNS didn't take it: "+err.Error())
		return
	}
	if result == nil {
		h.getDNS(w, r, auth.Principal{})
		return
	}
	api.OK(w, http.StatusOK, result)
}

func (h *handlers) getZone(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	s := h.localDNS(w)
	if s == nil {
		return
	}
	name := strings.ToLower(r.PathValue("zone"))
	set := s.Settings()
	var zone *zoneInfo
	for _, z := range h.zones(set) {
		if z.Name == name {
			z := z
			zone = &z
		}
	}
	if zone == nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such domain")
		return
	}
	records := []store.DNSRecord{}
	for _, rec := range set.Records {
		if rec.Zone == name {
			records = append(records, rec)
		}
	}
	sort.SliceStable(records, func(i, j int) bool { return records[i].Name < records[j].Name })
	gen := h.generated(set)[name]
	if gen == nil {
		gen = []generatedRecord{}
	}
	nets := map[string]string{}
	for _, n := range s.Networks {
		if n.IP != "" && n.Port > 0 {
			nets[n.Name] = n.IP
		}
	}
	api.OK(w, http.StatusOK, map[string]any{"zone": zone, "records": records, "generated": gen, "addresses": nets})
}

func (h *handlers) putZone(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	s := h.localDNS(w)
	if s == nil {
		return
	}
	var in store.DNSZone
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	existing := strings.ToLower(r.PathValue("zone"))
	if existing != "" {
		in.Name = existing
	}
	if err := localdns.ValidateZone(&in); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	if in.Name == h.d.Config.Domain {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, in.Name+" is Homeflare's own domain: it's always answered")
		return
	}
	h.updateDNS(w, r, func(set *store.DNSSettings) error {
		for i := range set.Zones {
			if set.Zones[i].Name == in.Name {
				if existing == "" {
					return errorf("%s is already added", in.Name)
				}
				set.Zones[i].Local, set.Zones[i].Comment = in.Local, in.Comment
				in = set.Zones[i]
				return nil
			}
		}
		if existing != "" {
			return errorf("not found: no such domain")
		}
		in.CreatedOn = h.d.Now().UTC()
		set.Zones = append(set.Zones, in)
		sort.Slice(set.Zones, func(i, j int) bool { return set.Zones[i].Name < set.Zones[j].Name })
		return nil
	}, &in)
}

func (h *handlers) deleteZone(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.localDNS(w) == nil {
		return
	}
	name := strings.ToLower(r.PathValue("zone"))
	h.updateDNS(w, r, func(set *store.DNSSettings) error {
		n := len(set.Zones)
		set.Zones = slices.DeleteFunc(set.Zones, func(z store.DNSZone) bool { return z.Name == name })
		if len(set.Zones) == n {
			return errorf("not found: no such domain")
		}
		set.Records = slices.DeleteFunc(set.Records, func(r store.DNSRecord) bool { return r.Zone == name })
		return nil
	}, map[string]any{})
}

func (h *handlers) putRecord(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	s := h.localDNS(w)
	if s == nil {
		return
	}
	var in store.DNSRecord
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	zone := strings.ToLower(r.PathValue("zone"))
	in.Zone = zone
	// Names are relative to the zone, as in Cloudflare's form, unless they
	// already end with it.
	in.Name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(in.Name), "."))
	switch {
	case in.Name == "@" || in.Name == "":
		in.Name = zone
	case in.Name != zone && !strings.HasSuffix(in.Name, "."+zone):
		in.Name += "." + zone
	}
	if err := localdns.ValidateRecord(&in); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	set := s.Settings()
	if !slices.Contains(h.zoneNames(set), zone) {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such domain")
		return
	}
	if localdns.ZoneOf(in.Name, []string{zone}) != zone {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, in.Name+" isn't in "+zone)
		return
	}
	id := r.PathValue("id")
	h.updateDNS(w, r, func(set *store.DNSSettings) error {
		if id == "" {
			if len(set.Records) >= 1000 {
				return errorf("at most 1000 records")
			}
			in.ID, in.CreatedOn = auth.NewID(), h.d.Now().UTC()
			set.Records = append(set.Records, in)
			return nil
		}
		for i := range set.Records {
			if set.Records[i].ID == id && set.Records[i].Zone == zone {
				in.ID, in.CreatedOn = id, set.Records[i].CreatedOn
				set.Records[i] = in
				return nil
			}
		}
		return errorf("not found: no such record")
	}, &in)
}

func (h *handlers) deleteRecord(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.localDNS(w) == nil {
		return
	}
	zone, id := strings.ToLower(r.PathValue("zone")), r.PathValue("id")
	h.updateDNS(w, r, func(set *store.DNSSettings) error {
		n := len(set.Records)
		set.Records = slices.DeleteFunc(set.Records, func(r store.DNSRecord) bool { return r.ID == id && r.Zone == zone })
		if len(set.Records) == n {
			return errorf("not found: no such record")
		}
		return nil
	}, map[string]any{})
}

// dnsLookup: GET /dns/lookup?name=&type=A|AAAA|TXT asks each network's server.
func (h *handlers) dnsLookup(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	s := h.localDNS(w)
	if s == nil {
		return
	}
	name := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("name")))
	typ := strings.ToUpper(r.URL.Query().Get("type"))
	if name == "" || len(name) > 253 || strings.ContainsAny(name, " /\\") {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "give a name to look up")
		return
	}
	if typ != "AAAA" && typ != "TXT" {
		typ = "A"
	}
	api.OK(w, http.StatusOK, map[string]any{"name": name, "type": typ, "results": s.Lookup(r.Context(), name, typ)})
}

func errorf(format string, a ...any) error { return fmt.Errorf(format, a...) }

// domainEntry is a domain Homeflare knows: its own, one added to the
// resolver, one in the Cloudflare account, or several of these at once.
type domainEntry struct {
	Name       string `json:"name"`
	Builtin    bool   `json:"builtin,omitempty"`  // Homeflare's own domain
	Resolver   bool   `json:"resolver,omitempty"` // answered by Homeflare's resolver
	Local      bool   `json:"local,omitempty"`    // exists only on the resolver
	Cloudflare string `json:"cloudflare,omitempty"`
	Status     string `json:"status,omitempty"` // Cloudflare's zone status
	Records    int    `json:"records"`
	Generated  int    `json:"generated"`
	Comment    string `json:"comment,omitempty"`
}

type zoneLister interface {
	Zones(ctx context.Context) ([]dnscf.Zone, error)
}

var cfZones struct {
	sync.Mutex
	at    time.Time
	zones []dnscf.Zone
	err   error
}

// cloudflareZones lists the account's zones, cached for a minute.
func (h *handlers) cloudflareZones(ctx context.Context) ([]dnscf.Zone, error, bool) {
	if h.d.Edge == nil || h.d.Edge.DNS == nil {
		return nil, nil, false
	}
	zl, ok := h.d.Edge.DNS.(zoneLister)
	if !ok {
		return nil, nil, false
	}
	cfZones.Lock()
	defer cfZones.Unlock()
	if time.Since(cfZones.at) > time.Minute || ctx.Value(refreshKey{}) != nil {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		cfZones.zones, cfZones.err = zl.Zones(c)
		cancel()
		cfZones.at = time.Now()
	}
	return cfZones.zones, cfZones.err, true
}

type refreshKey struct{}

// listZones: GET /zones[?refresh=1], Homeflare's, the resolver's and
// Cloudflare's domains in one list.
func (h *handlers) listZones(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	byName := map[string]*domainEntry{}
	var order []string
	get := func(name string) *domainEntry {
		if e, ok := byName[name]; ok {
			return e
		}
		e := &domainEntry{Name: name}
		byName[name] = e
		order = append(order, name)
		return e
	}
	if h.d.Config.Domain != "" {
		e := get(h.d.Config.Domain)
		e.Builtin, e.Resolver = true, h.d.LocalDNS != nil
	}
	if h.d.LocalDNS != nil {
		for _, z := range h.zones(h.d.LocalDNS.Settings()) {
			e := get(z.Name)
			e.Resolver, e.Local, e.Records, e.Generated, e.Comment = true, z.Local, z.Records, z.Generated, z.Comment
		}
	}
	ctx := r.Context()
	if r.URL.Query().Get("refresh") != "" {
		ctx = context.WithValue(ctx, refreshKey{}, true)
	}
	out := map[string]any{"resolver": h.d.LocalDNS != nil, "cloudflare": false}
	if zones, err, ok := h.cloudflareZones(ctx); ok {
		out["cloudflare"] = true
		if err != nil {
			out["cloudflare_error"] = err.Error()
		}
		for _, z := range zones {
			e := get(z.Name)
			e.Cloudflare, e.Status = z.ID, z.Status
		}
	}
	list := make([]domainEntry, 0, len(order))
	for _, n := range order {
		list = append(list, *byName[n])
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Builtin != list[j].Builtin {
			return list[i].Builtin
		}
		return list[i].Name < list[j].Name
	})
	out["domains"] = list
	api.OK(w, http.StatusOK, out)
}
