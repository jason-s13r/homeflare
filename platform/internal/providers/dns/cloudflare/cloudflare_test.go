package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/providers/dns"
)

// fakeCF is a tiny stand-in for Cloudflare's zones and DNS records API.
type fakeCF struct {
	mu      sync.Mutex
	zones   map[string]string // name -> id
	records map[string]apiRecord
	next    int
}

func (f *fakeCF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ok := func(v any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "errors": []any{}, "result": v})
	}
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(403)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []any{map[string]any{"code": 10000, "message": "Authentication error"}}})
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == "GET" && r.URL.Path == "/zones":
		out := []map[string]string{}
		if id, ok := f.zones[r.URL.Query().Get("name")]; ok {
			out = append(out, map[string]string{"id": id, "name": r.URL.Query().Get("name")})
		}
		ok(out)
	case len(parts) == 3 && parts[2] == "dns_records" && r.Method == "GET":
		out := []apiRecord{}
		for _, rec := range f.records {
			if rec.Name == r.URL.Query().Get("name") {
				out = append(out, rec)
			}
		}
		ok(out)
	case len(parts) == 3 && parts[2] == "dns_records" && r.Method == "POST":
		var rec apiRecord
		_ = json.NewDecoder(r.Body).Decode(&rec)
		f.next++
		rec.ID = "rec" + string(rune('0'+f.next))
		f.records[rec.ID] = rec
		ok(rec)
	case len(parts) == 4 && r.Method == "PUT":
		var rec apiRecord
		_ = json.NewDecoder(r.Body).Decode(&rec)
		rec.ID = parts[3]
		f.records[rec.ID] = rec
		ok(rec)
	case len(parts) == 4 && r.Method == "DELETE":
		if _, exists := f.records[parts[3]]; !exists {
			w.WriteHeader(404)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []any{map[string]any{"code": 81044, "message": "Record not found"}}})
			return
		}
		delete(f.records, parts[3])
		ok(map[string]string{"id": parts[3]})
	default:
		w.WriteHeader(404)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []any{map[string]any{"code": 7003, "message": "no route"}}})
	}
}

func setup(t *testing.T) (*fakeCF, *Client) {
	f := &fakeCF{zones: map[string]string{"example.co.nz": "zone1"}, records: map[string]apiRecord{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, &Client{Token: "tok", BaseURL: srv.URL}
}

func TestUpsertCreatesUpdatesAndSwitchesType(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	ref, err := c.Upsert(ctx, dns.Record{Name: "app.example.co.nz", Type: "A", Content: "192.168.1.10"}, nil)
	if err != nil || ref.ZoneID != "zone1" || ref.ZoneName != "example.co.nz" {
		t.Fatalf("create: %+v %v", ref, err)
	}
	if rec := f.records[ref.ID]; rec.Comment != Comment || rec.Proxied {
		t.Fatalf("record: %+v", rec)
	}
	ref2, err := c.Upsert(ctx, dns.Record{Name: "app.example.co.nz", Type: "A", Content: "192.168.1.11"}, &ref)
	if err != nil || ref2.ID != ref.ID || f.records[ref.ID].Content != "192.168.1.11" {
		t.Fatalf("update: %+v %v", ref2, err)
	}
	ref3, err := c.Upsert(ctx, dns.Record{Name: "app.example.co.nz", Type: "CNAME", Content: "t.cfargotunnel.com", Proxied: true}, &ref2)
	if err != nil || len(f.records) != 1 || f.records[ref3.ID].Type != "CNAME" {
		t.Fatalf("switch type: %+v %v %+v", ref3, err, f.records)
	}
	if err := c.Delete(ctx, ref3); err != nil || len(f.records) != 0 {
		t.Fatalf("delete: %v %+v", err, f.records)
	}
	if err := c.Delete(ctx, ref3); err != nil {
		t.Fatalf("delete twice: %v", err)
	}
}

func TestUpsertLeavesOtherRecordsAlone(t *testing.T) {
	f, c := setup(t)
	f.records["mine"] = apiRecord{ID: "mine", Name: "www.example.co.nz", Type: "A", Content: "1.2.3.4"}
	_, err := c.Upsert(context.Background(), dns.Record{Name: "www.example.co.nz", Type: "A", Content: "10.0.0.1"}, nil)
	if !errors.Is(err, dns.ErrConflict) && (err == nil || !strings.Contains(err.Error(), dns.ErrConflict.Error())) {
		t.Fatalf("err = %v", err)
	}
	if f.records["mine"].Content != "1.2.3.4" {
		t.Fatal("unmanaged record changed")
	}
}

func TestNoZone(t *testing.T) {
	_, c := setup(t)
	_, err := c.Upsert(context.Background(), dns.Record{Name: "x.other.com", Type: "A", Content: "1.1.1.1"}, nil)
	if !errors.Is(err, dns.ErrNoZone) {
		t.Fatalf("err = %v", err)
	}
}

func TestZones(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/zones" || r.URL.Query().Get("page") != "1" {
			http.Error(w, "unexpected", 400)
			return
		}
		fmt.Fprint(w, `{"success":true,"errors":[],"result":[{"id":"z1","name":"1j.nz","status":"active"},{"id":"z2","name":"qot.nz","status":"pending"}]}`)
	}))
	defer srv.Close()
	zones, err := (&Client{Token: "t", BaseURL: srv.URL}).Zones(context.Background())
	if err != nil || len(zones) != 2 || zones[1].Name != "qot.nz" || zones[1].Status != "pending" {
		t.Fatal(zones, err)
	}
}
