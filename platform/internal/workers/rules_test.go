package workers

import (
	"encoding/json"
	"testing"
)

func TestModuleRules(t *testing.T) {
	rules, err := moduleRules([]Module{
		{Name: "index.js", Type: "application/javascript+module"},
		{Name: "chunk.js", Type: "application/octet-stream"},
		{Name: "e4e1-kumo.css.br.bin", Type: "application/octet-stream"},
		{Name: "8431-kumo.js.br.bin", Type: "application/octet-stream"},
		{Name: "schema.sql", Type: "text/plain; charset=utf-8"},
		{Name: "add.wasm", Type: "application/wasm"},
		{Name: "index.js.map", Type: "application/source-map"},
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(rules)
	want := `[{"globs":["**/*.bin"],"type":"Data"},{"globs":["**/*.sql"],"type":"Text"},{"globs":["**/*.wasm"],"type":"CompiledWasm"}]`
	if string(b) != want {
		t.Fatalf("rules:\n%s\nwant:\n%s", b, want)
	}
	if _, err := moduleRules([]Module{{Name: "a.txt", Type: "text/plain"}, {Name: "b.txt", Type: "application/octet-stream"}}); err == nil {
		t.Fatal("one extension with two types was accepted")
	}
	if _, err := moduleRules([]Module{{Name: "blob", Type: "application/octet-stream"}}); err == nil {
		t.Fatal("a Data module without an extension was accepted")
	}
}
