package diskusage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDataDirAndDisk(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "logs", "app"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "logs", "app", "a.jsonl"), make([]byte, 3000), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "state.json"), make([]byte, 10), 0o644)
	c := &Collector{DataDir: dir}
	c.Measure(context.Background())
	s, running := c.Last()
	if s == nil || running {
		t.Fatalf("no snapshot: %v %v", s, running)
	}
	if s.Disk == nil || s.Disk.Total <= 0 || s.Disk.Used > s.Disk.Total {
		t.Errorf("disk: %+v", s.Disk)
	}
	if len(s.Data) != 2 || s.Data[0].Name != "logs" || s.Data[0].Size != 3000 || s.Data[1].Size != 10 {
		t.Errorf("data: %+v", s.Data)
	}
}
