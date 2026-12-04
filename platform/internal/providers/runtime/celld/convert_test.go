package celld

import (
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

func cfg(raw map[string]any) wrangler.Config {
	return wrangler.Config{Path: "wrangler.jsonc", Raw: raw}
}

func TestConvertPalmLikeConfig(t *testing.T) {
	c := cfg(map[string]any{
		"name":               "palm-1jnz",
		"main":               "src/index.ts",
		"compatibility_date": "2026-01-01",
		"account_id":         "abc",
		"observability":      map[string]any{"enabled": true},
		"routes":             []any{map[string]any{"pattern": "1j.nz", "custom_domain": true}},
		"vars":               map[string]any{"MODE": "prod"},
		"version_metadata":   map[string]any{"binding": "CF_VERSION"},
		"d1_databases":       []any{map[string]any{"binding": "DB", "database_name": "palm"}},
	})
	out, err := Convert(c, Options{Name: "palm", Secrets: map[string]string{"TOKEN": "s3cret"}, VersionID: "v123"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"routes", "account_id", "observability", "version_metadata"} {
		if _, ok := out.Config[k]; ok {
			t.Errorf("%q should be removed", k)
		}
	}
	if out.Config["name"] != "palm" {
		t.Errorf("name = %v", out.Config["name"])
	}
	vars := out.Config["vars"].(map[string]any)
	if vars["MODE"] != "prod" || vars["TOKEN"] != "s3cret" {
		t.Errorf("vars = %#v", vars)
	}
	if vars["CF_VERSION"] != "v123" {
		t.Errorf("version metadata = %#v", vars["CF_VERSION"])
	}
	if len(out.Routes) != 1 || !out.Routes[0].CustomDomain {
		t.Errorf("routes = %+v", out.Routes)
	}
	if _, ok := out.Config["d1_databases"]; !ok {
		t.Error("d1_databases should pass through")
	}
	if len(out.Warnings) == 0 {
		t.Error("expected warnings for ignored keys")
	}
}

func TestConvertRejectsUnsupportedBindings(t *testing.T) {
	_, err := Convert(cfg(map[string]any{"name": "x", "ai": map[string]any{"binding": "AI"}, "media": map[string]any{}}), Options{})
	if err == nil || !strings.Contains(err.Error(), "Workers AI") || !strings.Contains(err.Error(), "Media") {
		t.Fatalf("err = %v", err)
	}
}

func TestConvertMediaNeedsTheMediaService(t *testing.T) {
	media := map[string]any{"name": "x", "media": map[string]any{"binding": "MEDIA"}}
	if _, err := Convert(cfg(media), Options{}); err == nil || !strings.Contains(err.Error(), "HOMEFLARE_MEDIA") {
		t.Fatalf("without the media service: err = %v", err)
	}
	out, err := Convert(cfg(media), Options{Media: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := out.Config["media"].(map[string]any); got["binding"] != "MEDIA" {
		t.Fatalf("media = %v", out.Config["media"])
	}
}

func TestConvertRejectsUnknownKeys(t *testing.T) {
	_, err := Convert(cfg(map[string]any{"name": "x", "something_new": true}), Options{})
	if err == nil || !strings.Contains(err.Error(), "something_new") {
		t.Fatalf("err = %v", err)
	}
}

func TestConvertSecretClash(t *testing.T) {
	_, err := Convert(cfg(map[string]any{"name": "x", "vars": map[string]any{"A": "1"}}), Options{Secrets: map[string]string{"A": "2"}})
	if err == nil {
		t.Fatal("expected clash error")
	}
}

func TestConvertInvalidName(t *testing.T) {
	if _, err := Convert(cfg(map[string]any{"name": "Bad_Name"}), Options{}); err == nil {
		t.Fatal("expected invalid name error")
	}
}

func TestConvertNonStringVarsBecomeJSON(t *testing.T) {
	out, err := Convert(cfg(map[string]any{"name": "x", "vars": map[string]any{
		"LIMIT": float64(5), "FLAGS": map[string]any{"a": true}, "S": "plain",
	}}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	vars := out.Config["vars"].(map[string]any)
	if vars["LIMIT"] != "5" || vars["FLAGS"] != `{"a":true}` || vars["S"] != "plain" {
		t.Fatalf("vars = %#v", vars)
	}
}

func TestConvertVarsAndQueueConsumers(t *testing.T) {
	c := cfg(map[string]any{
		"name": "palm-staging", "main": "index.ts",
		"vars": map[string]any{"MODE": "config", "KEEP": "yes"},
		"queues": map[string]any{
			"producers": []any{map[string]any{"binding": "QUEUE", "queue": "palm-staging"}},
			"consumers": []any{
				map[string]any{"queue": "palm-staging", "max_batch_size": 10},
				map[string]any{"queue": "other"},
			},
		},
	})
	out, err := Convert(c, Options{
		Vars:           map[string]any{"MODE": "dashboard"},
		QueueConsumers: []map[string]any{{"queue": "palm-staging", "max_batch_size": 1, "max_retries": 5}},
	})
	if err != nil {
		t.Fatal(err)
	}
	vars := out.Config["vars"].(map[string]any)
	if vars["MODE"] != "dashboard" || vars["KEEP"] != "yes" {
		t.Errorf("vars = %#v", vars)
	}
	q := out.Config["queues"].(map[string]any)
	cons := q["consumers"].([]any)
	if len(cons) != 2 || q["producers"] == nil {
		t.Fatalf("queues = %#v", q)
	}
	got := map[string]map[string]any{}
	for _, c := range cons {
		m := c.(map[string]any)
		got[m["queue"].(string)] = m
	}
	if got["palm-staging"]["max_batch_size"] != 1 || got["palm-staging"]["max_retries"] != 5 || got["other"] == nil {
		t.Errorf("consumers = %#v", cons)
	}
}
