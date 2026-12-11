package telemetry

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestCellsAndClasses(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	ts := now.UnixMilli()
	lines := `{"timestamp":` + itoa(ts) + `,"type":"fetch","outcome":"ok","cell":"Room:a","duration_ms":3}
{"timestamp":` + itoa(ts) + `,"type":"alarm","outcome":"ok","cell":"a"}
{"timestamp":` + itoa(ts) + `,"type":"fetch","outcome":"exception","cell":"Game:b"}
{"timestamp":` + itoa(ts) + `,"type":"alarm","outcome":"ok","cell":"c"}
{"timestamp":` + itoa(ts) + `,"type":"fetch","outcome":"ok"}
`
	os.MkdirAll(filepath.Join(dir, "app"), 0o755)
	if err := os.WriteFile(filepath.Join(dir, "app", "2026-12-11.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Service{Dir: dir}
	since, until := ts-3600_000, ts+1
	cells, err := s.Cells("app", "Room", since, until)
	if err != nil {
		t.Fatal(err)
	}
	// a: its fetch and its bare-id alarm; c: never seen with a class.
	if len(cells) != 2 || cells[0].ID != "a" || cells[0].Requests != 1 || cells[0].Alarms != 1 || cells[1].ID != "c" {
		t.Fatalf("cells = %+v", cells)
	}
	classes, err := s.Classes("app", since, until)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][3]int{"": {0, 1, 0}, "Game": {1, 0, 1}, "Room": {1, 1, 0}}
	if len(classes) != len(want) {
		t.Fatalf("classes = %+v", classes)
	}
	for _, c := range classes {
		if w := want[c.Class]; w != [3]int{c.Requests, c.Alarms, c.Errors} {
			t.Fatalf("%s = %+v, want %v", c.Class, c, w)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
