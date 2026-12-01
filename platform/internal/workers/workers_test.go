package workers

import (
	"reflect"
	"testing"
	"time"
)

func TestMergeSteps(t *testing.T) {
	got := mergeSteps("v3", []map[string]any{
		{"new_sqlite_classes": []any{"GameRoom"}},
		{"new_sqlite_classes": []any{"Pairing"}},
		{"renamed_classes": []any{map[string]any{"from": "A", "to": "B"}}},
	})
	want := map[string]any{
		"tag":                "v3",
		"new_sqlite_classes": []any{"GameRoom", "Pairing"},
		"renamed_classes":    []any{map[string]any{"from": "A", "to": "B"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestAssetTokens(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	a := &Assets{Dir: t.TempDir(), Key: []byte("k"), Now: func() time.Time { return now }}
	h := "0123456789abcdef0123456789abcdef"
	tok, buckets, err := a.Start("app", map[string]ManifestEntry{"/x.txt": {Hash: h, Size: 1}})
	if err != nil || len(buckets) != 1 {
		t.Fatalf("start: %v %v", buckets, err)
	}
	if _, err := a.Manifest(tok, "app"); err == nil {
		t.Fatal("an upload token isn't a completion token")
	}
	done, err := a.Upload(tok, map[string][]byte{h: []byte("x")})
	if err != nil || done == "" {
		t.Fatalf("upload: %q %v", done, err)
	}
	if _, err := a.Manifest(done, "other"); err == nil {
		t.Fatal("completion token used for another app")
	}
	if m, err := a.Manifest(done, "app"); err != nil || m["/x.txt"].Hash != h {
		t.Fatalf("manifest: %v %v", m, err)
	}
	// Everything already stored: the session completes at once.
	tok2, buckets, _ := a.Start("app", map[string]ManifestEntry{"/y.txt": {Hash: h, Size: 1}})
	if len(buckets) != 0 {
		t.Fatalf("buckets: %v", buckets)
	}
	if _, err := a.Manifest(tok2, "app"); err != nil {
		t.Fatalf("immediate completion: %v", err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := a.Manifest(done, "app"); err == nil {
		t.Fatal("expired token accepted")
	}
	if _, _, err := a.Start("app", map[string]ManifestEntry{"/../etc/passwd": {Hash: h}}); err == nil {
		t.Fatal("path escape accepted")
	}
}
