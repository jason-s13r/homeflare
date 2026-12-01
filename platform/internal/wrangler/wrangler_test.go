package wrangler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadJSONCWithCommentsAndTrailingCommas(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "wrangler.jsonc", `{
		// a comment
		"name": "palm",
		"main": "src/index.ts",
		"routes": [{ "pattern": "1j.nz", "custom_domain": true }, "1j.nz/*",],
	}`)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name() != "palm" {
		t.Fatalf("name = %q", cfg.Name())
	}
	routes := cfg.Routes()
	if len(routes) != 2 || !routes[0].CustomDomain || routes[1].Pattern != "1j.nz/*" {
		t.Fatalf("routes = %+v", routes)
	}
}

func TestLoadTOMLNormalizesNumbers(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "wrangler.toml", `
name = "tessera"
main = "index.js"
route = "tessera.example.com/*"

[vars]
LIMIT = 5

[[d1_databases]]
binding = "DB"
database_name = "tessera"
`)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	vars := cfg.Raw["vars"].(map[string]any)
	if vars["LIMIT"] != float64(5) {
		t.Fatalf("LIMIT = %#v (want float64 like JSON)", vars["LIMIT"])
	}
	if _, ok := cfg.Raw["d1_databases"].([]any); !ok {
		t.Fatalf("d1_databases = %#v", cfg.Raw["d1_databases"])
	}
	if r := cfg.Routes(); len(r) != 1 || r[0].Pattern != "tessera.example.com/*" {
		t.Fatalf("routes = %+v", r)
	}
}

func TestPrefersJSONCOverTOML(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "wrangler.toml", `name = "from-toml"`)
	write(t, dir, "wrangler.jsonc", `{"name": "from-jsonc"}`)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name() != "from-jsonc" {
		t.Fatalf("name = %q", cfg.Name())
	}
}

func TestNoConfig(t *testing.T) {
	if _, err := Load(t.TempDir()); err != ErrNoConfig {
		t.Fatalf("err = %v", err)
	}
}

func TestForEnv(t *testing.T) {
	cfg := Config{Path: "wrangler.jsonc", Raw: map[string]any{
		"name": "palm",
		"vars": map[string]any{"MODE": "prod"},
		"env": map[string]any{
			"staging": map[string]any{"vars": map[string]any{"MODE": "staging"}},
		},
	}}
	base, err := cfg.ForEnv("")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := base.Raw["env"]; ok || base.Name() != "palm" {
		t.Fatalf("base = %#v", base.Raw)
	}
	st, err := cfg.ForEnv("staging")
	if err != nil {
		t.Fatal(err)
	}
	if st.Name() != "palm-staging" || st.Raw["vars"].(map[string]any)["MODE"] != "staging" {
		t.Fatalf("staging = %#v", st.Raw)
	}
	if _, err := cfg.ForEnv("nope"); err == nil {
		t.Fatal("expected error for unknown env")
	}
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"hello": true, "a": true, "palm-staging": true, "0x": true,
		"": false, "-a": false, "a-": false, "Hello": false, "a_b": false,
		strings.Repeat("a", 45): true, strings.Repeat("a", 46): false,
	} {
		if ValidName(name) != want {
			t.Errorf("ValidName(%q) = %v", name, !want)
		}
	}
}
