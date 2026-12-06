package homeflare

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAbout(t *testing.T) {
	dir := t.TempDir()
	changelog := "# Changelog\n\n## platform@0.1.0 (2026-12-06)\n\n### Features\n\n- show the version\n"
	if err := os.WriteFile(filepath.Join(dir, "platform.md"), []byte(changelog), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOMEFLARE_CHANGELOG_DIR", dir)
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
	if v.Changelogs["platform"] != changelog || v.Changelogs["dashboard"] != "" {
		t.Errorf("changelogs: %q", v.Changelogs)
	}
}
