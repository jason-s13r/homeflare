package resources

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func writeProc(t *testing.T, dir string, busy, idle int64, availKB int64) {
	t.Helper()
	stat := "cpu  " + itoa(busy) + " 0 0 " + itoa(idle) + " 0 0 0 0 0 0\ncpu0 1 0 0 1 0 0 0 0 0 0\ncpu1 1 0 0 1 0 0 0 0 0 0\nintr 1\n"
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600); err != nil {
		t.Fatal(err)
	}
	mem := "MemTotal:        8000000 kB\nMemFree:          100 kB\nMemAvailable:    " + itoa(availKB) + " kB\n"
	if err := os.WriteFile(filepath.Join(dir, "meminfo"), []byte(mem), 0o600); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int64) string { return string(appendInt(nil, n)) }
func appendInt(b []byte, n int64) []byte {
	if n >= 10 {
		b = appendInt(b, n/10)
	}
	return append(b, byte('0'+n%10))
}

func TestHostSamplesAndRollups(t *testing.T) {
	proc, data := t.TempDir(), t.TempDir()
	c := &clock{time.Date(2026, 12, 3, 10, 0, 5, 0, time.UTC)}
	s := &Sampler{Dir: data, ProcDir: proc, Interval: 10 * time.Second, Now: c.now}
	busy, idle := int64(1000), int64(9000)
	for i := 0; i < 8; i++ {
		writeProc(t, proc, busy, idle, 6000000)
		s.SampleOnce(context.Background())
		busy += 50 // 50 busy + 50 idle jiffies per step: half of both CPUs
		idle += 50
		c.t = c.t.Add(10 * time.Second)
	}
	latest := s.Latest()[Host]
	if latest.CPU != 100 || latest.Mem != 2000000*1024 || latest.MemLimit != 8000000*1024 || latest.NetRx != -1 {
		t.Fatalf("latest: %+v", latest)
	}
	since := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC).UnixMilli()
	recent, err := s.Query(Host, since, c.t.UnixMilli(), 10_000)
	if err != nil || len(recent) != 7 {
		t.Fatalf("recent: %d %v", len(recent), err)
	}
	// The first minute was written when the second began.
	b, err := os.ReadFile(filepath.Join(data, "host", "2026-12-03.jsonl"))
	if err != nil || len(b) == 0 {
		t.Fatalf("minute file: %v", err)
	}
	mins, _ := s.Query(Host, since-3_600_000, c.t.UnixMilli(), 60_000)
	if len(mins) != 2 || mins[0].CPU != 100 || mins[0].CPUMax != 100 {
		t.Fatalf("minutes: %+v", mins)
	}
	if _, err := s.Query("container:../x", 0, 1, 1); err == nil {
		t.Fatal("bad key accepted")
	}
}

func TestRateRestart(t *testing.T) {
	t0 := time.Unix(0, 0)
	p := counters{t: t0, cpu: 5e9, rx: 100, tx: 0, rd: 0, wr: 0, mem: 1}
	c := counters{t: t0.Add(10 * time.Second), cpu: 1e9, rx: 10, mem: 1}
	if _, ok := rate("container:x", p, c); ok {
		t.Fatal("restart counted")
	}
	c = counters{t: t0.Add(10 * time.Second), cpu: 7e9, rx: 1100, tx: 0, rd: -1, wr: -1, mem: 5, pids: 3}
	smp, ok := rate("container:x", p, c)
	if !ok || smp.CPU != 20 || smp.NetRx != 100 || smp.DiskR != -1 || smp.PIDs != 3 {
		t.Fatalf("%+v", smp)
	}
}

func TestQueryAfterRestart(t *testing.T) {
	proc, data := t.TempDir(), t.TempDir()
	c := &clock{time.Date(2026, 12, 3, 10, 0, 5, 0, time.UTC)}
	s := &Sampler{Dir: data, ProcDir: proc, Interval: 10 * time.Second, Now: c.now}
	busy, idle := int64(1000), int64(9000)
	for i := 0; i < 20; i++ {
		writeProc(t, proc, busy, idle, 6000000)
		s.SampleOnce(context.Background())
		busy, idle = busy+50, idle+50
		c.t = c.t.Add(10 * time.Second)
	}
	// A new sampler on the same files: memory is empty, the minutes remain.
	s2 := &Sampler{Dir: data, ProcDir: proc, Interval: 10 * time.Second, Now: c.now}
	got, err := s2.Query(Host, c.t.Add(-15*time.Minute).UnixMilli(), c.t.UnixMilli(), 10_000)
	if err != nil || len(got) < 2 {
		t.Fatalf("after restart: %d %v", len(got), err)
	}
}
