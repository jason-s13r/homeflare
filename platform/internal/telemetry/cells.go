package telemetry

import (
	"sort"
	"strings"
)

// CellStat is one Durable Object's invocations in a range.
type CellStat struct {
	ID       string  `json:"id"`
	Requests int     `json:"requests"`
	Errors   int     `json:"errors"`
	Alarms   int     `json:"alarms"`
	P50Ms    float64 `json:"p50_ms"`
	P90Ms    float64 `json:"p90_ms"`
	P99Ms    float64 `json:"p99_ms"`
	WallMs   float64 `json:"wall_ms"` // summed
	Last     int64   `json:"last"`    // unix milliseconds
	durs     []float64
}

// Cells counts an app's invocations of class's objects in [since, until),
// busiest first. Events from before cells were named Class:id (a bare id)
// count for any class.
func (s *Service) Cells(app, class string, since, until int64) ([]CellStat, error) {
	by := map[string]*CellStat{}
	err := s.scan(app, since, until, func(ev Event) {
		if ev.Cell == "" || ev.Type == "startup" {
			return
		}
		c, id, ok := strings.Cut(ev.Cell, ":")
		if !ok {
			id = c
		} else if c != class {
			return
		}
		st := by[id]
		if st == nil {
			st = &CellStat{ID: id}
			by[id] = st
		}
		if ev.Type == "alarm" {
			st.Alarms++
		} else {
			st.Requests++
		}
		if ev.Outcome != "" && ev.Outcome != "ok" {
			st.Errors++
		}
		st.WallMs += ev.DurationMs
		st.durs = append(st.durs, ev.DurationMs)
		if ev.Timestamp > st.Last {
			st.Last = ev.Timestamp
		}
	})
	out := make([]CellStat, 0, len(by))
	for _, st := range by {
		st.P50Ms, st.P90Ms, _, st.P99Ms = quantiles(st.durs)
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Requests+out[i].Alarms, out[j].Requests+out[j].Alarms
		if a != b {
			return a > b
		}
		return out[i].ID < out[j].ID
	})
	return out, err
}
