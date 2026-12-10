package workerd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// tessera is Tessera's Wrangler config, plus what Homeflare adds.
const tessera = `{
  "name": "tessera", "main": "index.js", "compatibility_date": "2026-10-01",
  "assets": {"binding": "ASSETS", "directory": "assets", "not_found_handling": "single-page-application", "run_worker_first": ["/api/*"]},
  "d1_databases": [{"binding": "DB", "database_id": "d35f", "database_name": "tessera"}],
  "durable_objects": {"bindings": [{"class_name": "GameRoom", "name": "GAMES", "script_name": "tessera"}]},
  "migrations": [{"new_sqlite_classes": ["GameRoom"], "tag": "v3"}],
  "r2_buckets": [{"binding": "ARCHIVE", "bucket_name": "tessera-archive"}],
  "vars": {"KEEP_DAYS": "30", "LIMITS": {"max": 4}},
  "version_metadata": {"binding": "VERSION"},
  "routes": ["tessera.example.com"],
  "observability": {"enabled": true}
}`

func project(t *testing.T, config string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "wrangler.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte("export default {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDeployTessera(t *testing.T) {
	root := t.TempDir()
	r := &Runtime{Root: root}
	at := time.Date(2026, 12, 11, 1, 2, 3, 0, time.UTC)
	res, err := r.Deploy(context.Background(), runtime.DeployRequest{
		App: "tessera", ProjectDir: project(t, tessera),
		Secrets:   map[string]string{"TOKEN": "s3cret"},
		VersionID: "abc", VersionTag: "v1", VersionTime: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.RuntimeVersion != "abc" {
		t.Errorf("version %q", res.RuntimeVersion)
	}
	b, err := os.ReadFile(filepath.Join(r.Dir("tessera"), "wrangler.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"routes", "observability", "version_metadata"} {
		if _, ok := cfg[k]; ok {
			t.Errorf("%s passed to workerd", k)
		}
	}
	vars := cfg["vars"].(map[string]any)
	if vars["TOKEN"] != "s3cret" || vars["KEEP_DAYS"] != "30" {
		t.Errorf("vars %v", vars)
	}
	if m, ok := vars["LIMITS"].(map[string]any); !ok || m["max"] != float64(4) {
		t.Errorf("JSON var %#v", vars["LIMITS"])
	}
	vm, ok := vars["VERSION"].(map[string]any)
	if !ok || vm["id"] != "abc" || vm["tag"] != "v1" || vm["timestamp"] != "2026-12-11T01:02:03.000Z" {
		t.Errorf("version_metadata %#v", vars["VERSION"])
	}
	do := cfg["durable_objects"].(map[string]any)["bindings"].([]any)[0].(map[string]any)
	if _, ok := do["script_name"]; ok || do["class_name"] != "GameRoom" {
		t.Errorf("durable object binding %v", do)
	}
	if _, err := os.Stat(filepath.Join(r.Dir("tessera"), "index.js")); err != nil {
		t.Error("project not copied")
	}
	if fi, _ := os.Stat(filepath.Join(r.Dir("tessera"), "wrangler.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("config mode %v", fi.Mode())
	}
	if !r.restart["tessera"] {
		t.Error("deploy didn't ask for a restart")
	}

	// A second deploy replaces the first, leaving nothing else behind.
	if _, err := r.Deploy(context.Background(), runtime.DeployRequest{App: "tessera", ProjectDir: project(t, tessera)}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "tessera"))
	if len(entries) != 1 || entries[0].Name() != "current" {
		t.Errorf("left behind: %v", entries)
	}
}

func TestConvertRefuses(t *testing.T) {
	for config, want := range map[string]string{
		`{"name":"x","main":"i.js","compatibility_date":"2026-10-01","send_email":[{"name":"E"}]}`:                                                          "Email Sending",
		`{"name":"x","main":"i.js","compatibility_date":"2026-10-01","services":[{"binding":"S","service":"y"}]}`:                                           "Service bindings",
		`{"name":"x","main":"i.js","compatibility_date":"2026-10-01","durable_objects":{"bindings":[{"name":"A","class_name":"A","script_name":"other"}]}}`: "another Worker's class",
		`{"name":"x","main":"i.js","compatibility_date":"2026-10-01","ai":{"binding":"AI"}}`:                                                                "Workers AI",
	} {
		dir := project(t, config)
		cfg, err := wrangler.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Convert(cfg, runtime.DeployRequest{App: "x"})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", config, err, want)
		}
	}
}
