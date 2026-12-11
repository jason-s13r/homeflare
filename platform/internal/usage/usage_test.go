package usage

import (
	"testing"
	"time"
)

func TestStoreAddsPerDay(t *testing.T) {
	now := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	s := &Store{Dir: t.TempDir(), Now: func() time.Time { return now }}
	for range 2 {
		if err := s.Add(map[string]Counts{"shop": {"requests": 3, "kv_reads": 1}}); err != nil {
			t.Fatal(err)
		}
	}
	again := &Store{Dir: s.Dir} // reads the file back
	days, err := again.Days("2026-12")
	if err != nil {
		t.Fatal(err)
	}
	if got := days["2026-12-11"]["shop"]["requests"]; got != 6 {
		t.Fatalf("requests: %v", got)
	}
}

func TestBuildVerdicts(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) // 9.5 days into 31
	days := map[string]map[string]Counts{
		"2026-12-09": {"front": {"requests": 150_000, "kv_writes": 500}, "admin": {"requests": 10}},
		"2026-12-10": {"front": {"requests": 50_000}},
	}
	r := Build(map[string][]string{"shop": {"front", "admin"}, "other": {"solo"}}, days, now)
	if len(r.Groups) != 2 || r.Groups[1].Pool != "shop" {
		t.Fatalf("groups: %+v", r.Groups)
	}
	g := r.Groups[1]
	req := g.Metrics["requests"]
	if req.Today != 50_000 || req.Month != 200_010 || req.MaxDay != 150_010 || req.Top[0].App != "front" {
		t.Fatalf("requests: %+v", req)
	}
	minV, midV, maxV := g.Verdicts[0], g.Verdicts[1], g.Verdicts[2]
	// 150k on the busiest day: over Free's 100k a day.
	if minV.Fits || minV.Worst != "requests" || minV.Percent != 150 {
		t.Fatalf("min: %+v", minV)
	}
	// ~653k projected: within Paid's 10M.
	if !midV.Fits || midV.CostUSD != 5 {
		t.Fatalf("mid: %+v", midV)
	}
	if !maxV.Fits {
		t.Fatalf("max: %+v", maxV)
	}
	if !r.Groups[0].Verdicts[0].Fits {
		t.Fatal("an idle group fits every tier")
	}
}
