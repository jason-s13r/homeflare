package pool

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRules(t *testing.T) {
	rules, err := ParseRules([]any{map[string]any{"type": "Text", "globs": []any{"**/*.md", "*.csv"}}})
	if err != nil || len(rules) != 2 || rules[0] != (Rule{"Text", ".md"}) || rules[1] != (Rule{"Text", ".csv"}) {
		t.Fatalf("%v %v", rules, err)
	}
	for _, bad := range []any{
		[]any{map[string]any{"type": "Text", "globs": []any{"src/**/*.md"}}},
		[]any{map[string]any{"type": "Nope", "globs": []any{"**/*.md"}}},
	} {
		if _, err := ParseRules(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

// With esbuild ($ESBUILD or on PATH): define replaces, and a rule loads .md
// as text.
func TestBundleDefineRules(t *testing.T) {
	esbuild := os.Getenv("ESBUILD")
	if esbuild == "" {
		var err error
		if esbuild, err = exec.LookPath("esbuild"); err != nil {
			t.Skip("no esbuild")
		}
	}
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "index.js"), []byte("import md from './a.md';\nexport default { fetch() { return new Response(md + VERSION); } };\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "a.md"), []byte("# hi"), 0o644)
	out := filepath.Join(dir, "out")
	if _, err := Bundle(esbuild, dir, "index.js", false, out, BundleOptions{Define: map[string]string{"VERSION": `"v7"`}, Rules: []Rule{{"Text", ".md"}}}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(out, "index.js"))
	if !strings.Contains(string(b), "# hi") || !strings.Contains(string(b), `"v7"`) {
		t.Errorf("bundle:\n%s", b)
	}
}
