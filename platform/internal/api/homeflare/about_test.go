package homeflare

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAbout(t *testing.T) {
	dir := t.TempDir()
	changelog := "# Changelog\n\n## v0.1.0 (2026-12-06)\n\n### Features\n\n- show the version\n"
	path := filepath.Join(dir, "CHANGELOG.md")
	if err := os.WriteFile(path, []byte(changelog), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOMEFLARE_CHANGELOG", path)
	e := newEnv(t)
	e.rt.features = []string{"media"}

	if r := e.do("GET", "/homeflare/v1/about", "", nil, ""); r.Success {
		t.Fatalf("about without a token: %d %s", r.Status, r.Result)
	}
	tok := e.setupAdmin()
	r := e.do("GET", "/homeflare/v1/about", tok, nil, "")
	if !r.Success {
		t.Fatalf("about: %d %+v", r.Status, r.Errors)
	}
	var v aboutView
	if err := json.Unmarshal(r.Result, &v); err != nil {
		t.Fatal(err)
	}
	if v.Version != "dev" || v.Celld.Image != runtimeImage() || len(v.Celld.Features) != 1 || v.Celld.Features[0] != "media" {
		t.Errorf("about: %s", r.Result)
	}
	if v.Changelog != changelog {
		t.Errorf("changelog: %q", v.Changelog)
	}
}
