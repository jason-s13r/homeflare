package convert

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoverFailsAnInterruptedConversion(t *testing.T) {
	s := &Service{Dir: t.TempDir()}
	// Cut off before anything moved, while the Worker was stopped: nothing
	// to undo, so no deploy service is needed.
	s.saveLocked(&Job{App: "w", State: "running", WasStopped: true})
	s.saveLocked(&Job{App: "done", State: "done"})
	s.Recover(context.Background())
	j, ok := s.Get("w")
	if !ok || j.State != "failed" || j.Error != "interrupted by a platform restart" {
		t.Fatalf("interrupted job = %+v", j)
	}
	if d, _ := s.Get("done"); d.State != "done" {
		t.Fatalf("finished job = %+v", d)
	}
	// Saved as failed, so the next start doesn't undo it again.
	s2 := &Service{Dir: s.Dir}
	s2.Recover(context.Background())
	if j, _ := s2.Get("w"); j.State != "failed" {
		t.Fatalf("after a second restart = %+v", j)
	}
}

func TestRemoveExportsKeepsOtherWorkers(t *testing.T) {
	dir := t.TempDir()
	s := &Service{Dir: dir}
	for _, d := range []string{"w-20261212025711", "w-20261212054131", "w-2-20261212054131", "w.job.json"} {
		if err := os.MkdirAll(filepath.Join(dir, "convert", d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.removeExports("w")
	left, _ := os.ReadDir(filepath.Join(dir, "convert"))
	var names []string
	for _, e := range left {
		names = append(names, e.Name())
	}
	if len(names) != 2 || names[0] != "w-2-20261212054131" || names[1] != "w.job.json" {
		t.Fatalf("left %v", names)
	}
}
