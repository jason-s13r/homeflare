package telemetry

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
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

// doEvents is an app's Durable Object events in [since, until), each with
// its class: workerd names a fetch's cell Class:id but an alarm's only by
// id, so a bare id takes the class it's seen with elsewhere ("" if never).
func (s *Service) doEvents(app string, since, until int64, fn func(class, id string, ev Event)) error {
	var evs []Event
	classOf := map[string]string{}
	err := s.scanMatching(app, since, until, []byte(`"cell":"`), func(ev Event) {
		if ev.Type == "startup" || ev.Cell == "" {
			return
		}
		ev.Logs, ev.Spans, ev.Exceptions = nil, nil, nil
		if c, id, ok := strings.Cut(ev.Cell, ":"); ok {
			classOf[id] = c
		}
		evs = append(evs, ev)
	})
	for _, ev := range evs {
		c, id, ok := strings.Cut(ev.Cell, ":")
		if !ok {
			c, id = classOf[ev.Cell], ev.Cell
		}
		fn(c, id, ev)
	}
	return err
}

// Cells counts an app's invocations of class's objects in [since, until),
// busiest first. An id never seen with a class counts for any class.
func (s *Service) Cells(app, class string, since, until int64) ([]CellStat, error) {
	by := map[string]*CellStat{}
	err := s.doEvents(app, since, until, func(c, id string, ev Event) {
		if c != class && c != "" {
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

// ClassStat is one Durable Object class's invocations in a range.
type ClassStat struct {
	Class    string `json:"class"`
	Requests int    `json:"requests"`
	Alarms   int    `json:"alarms"`
	Errors   int    `json:"errors"`
}

// Classes counts an app's Durable Object invocations in [since, until) by
// class, in one pass; class "" holds ids never seen with one.
func (s *Service) Classes(app string, since, until int64) ([]ClassStat, error) {
	by := map[string]*ClassStat{}
	err := s.doEvents(app, since, until, func(c, _ string, ev Event) {
		st := by[c]
		if st == nil {
			st = &ClassStat{Class: c}
			by[c] = st
		}
		if ev.Type == "alarm" {
			st.Alarms++
		} else {
			st.Requests++
		}
		if ev.Outcome != "" && ev.Outcome != "ok" {
			st.Errors++
		}
	})
	out := make([]ClassStat, 0, len(by))
	for _, st := range by {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Class < out[j].Class })
	return out, err
}

// scanMatching is scan for the events whose line holds needle, decoding
// only those: a busy Worker writes hundreds of megabytes a day, and a
// Durable Object's events are a small part of it. Events come in file
// order, not sorted.
func (s *Service) scanMatching(app string, since, until int64, needle []byte, fn func(Event)) error {
	first := time.UnixMilli(since).UTC().Format("2006-01-02")
	last := time.UnixMilli(until).UTC().Format("2006-01-02")
	dir := filepath.Join(s.Dir, app)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	for _, e := range entries {
		day := e.Name()
		if len(day) < 10 || day[:10] < first || day[:10] > last {
			continue
		}
		f, err := os.Open(filepath.Join(dir, day))
		if err != nil {
			return err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), maxLineSize*4)
		for sc.Scan() {
			line := sc.Bytes()
			if !bytes.Contains(line, needle) {
				continue
			}
			var ev Event
			if json.Unmarshal(line, &ev) == nil && ev.Timestamp >= since && ev.Timestamp < until {
				fn(ev)
			}
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
