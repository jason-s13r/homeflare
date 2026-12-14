package telemetry

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// Measures are what a series can chart, of the events matching a filter.
var Measures = []string{"requests", "invocations", "errors", "error_rate", "scheduled", "p50", "p90", "p95", "p99", "avg"}

// SeriesLine is one line of a chart: a group's value per bucket.
type SeriesLine struct {
	Key    string    `json:"key"`
	Total  float64   `json:"total"`  // over the whole range
	Events int       `json:"events"` // the events counted, which ranks groups
	Points []float64 `json:"points"`
	// Counts are the events in each bucket: where there are none, a
	// duration or a rate has no value (not 0).
	Counts []int `json:"counts"`
}

// Series is a measure over time, optionally split by a field, and the same
// measure an offset earlier to compare.
type Series struct {
	Since    int64        `json:"since"`
	Until    int64        `json:"until"`
	BucketMs int64        `json:"bucket_ms"`
	Measure  string       `json:"measure"`
	GroupBy  string       `json:"group_by,omitempty"`
	Lines    []SeriesLine `json:"lines"`
	// Other folds the groups past the top ones.
	Other *SeriesLine `json:"other,omitempty"`
	// Compare is the whole measure, ungrouped, CompareMs earlier, on the
	// same buckets.
	Compare   *SeriesLine `json:"compare,omitempty"`
	CompareMs int64       `json:"compare_ms,omitempty"`
}

// SeriesQuery says what to chart.
type SeriesQuery struct {
	Apps    []string
	Filter  Filter
	From    time.Time
	To      time.Time
	Step    time.Duration
	Measure string
	GroupBy string        // one of GroupFields, or empty
	Top     int           // groups shown; the rest are Other
	Compare time.Duration // 0 for none
}

type acc struct {
	events, errors []int
	durs           [][]float64
	n, errs        int
	all            []float64
}

func newAcc(n int, durs bool) *acc {
	a := &acc{events: make([]int, n), errors: make([]int, n)}
	if durs {
		a.durs = make([][]float64, n)
	}
	return a
}

func (a *acc) add(i int, ev Event, failed bool) {
	a.events[i]++
	a.n++
	if failed {
		a.errors[i]++
		a.errs++
	}
	if a.durs != nil {
		a.durs[i] = append(a.durs[i], ev.DurationMs)
		a.all = append(a.all, ev.DurationMs)
	}
}

func (a *acc) merge(b *acc) {
	for i := range a.events {
		a.events[i] += b.events[i]
		a.errors[i] += b.errors[i]
		if a.durs != nil {
			a.durs[i] = append(a.durs[i], b.durs[i]...)
		}
	}
	a.n += b.n
	a.errs += b.errs
	a.all = append(a.all, b.all...)
}

func durationMeasure(m string) bool {
	return m == "p50" || m == "p90" || m == "p95" || m == "p99" || m == "avg"
}

func reduce(m string, events, errors int, durs []float64) float64 {
	switch m {
	case "errors":
		return float64(errors)
	case "error_rate":
		if events == 0 {
			return 0
		}
		return float64(errors) / float64(events) * 100
	case "p50":
		return quantile(durs, 0.5)
	case "p90":
		return quantile(durs, 0.9)
	case "p95":
		return quantile(durs, 0.95)
	case "p99":
		return quantile(durs, 0.99)
	case "avg":
		if len(durs) == 0 {
			return 0
		}
		s := 0.0
		for _, d := range durs {
			s += d
		}
		return s / float64(len(durs))
	}
	return float64(events)
}

func (a *acc) line(key, m string) SeriesLine {
	l := SeriesLine{Key: key, Events: a.n, Points: make([]float64, len(a.events)), Counts: a.events}
	for i := range a.events {
		var d []float64
		if a.durs != nil {
			d = a.durs[i]
		}
		l.Points[i] = reduce(m, a.events[i], a.errors[i], d)
	}
	l.Total = reduce(m, a.n, a.errs, a.all)
	return l
}

// counts reports whether an event counts toward measure m. Requests and
// durations are of fetch events, unless the filter names types.
func counts(m string, ev Event, typed bool) bool {
	switch {
	case m == "scheduled":
		return ev.Type == "scheduled" || ev.Type == "alarm"
	case m == "requests" || durationMeasure(m):
		return typed || ev.Type == "fetch"
	}
	return true
}

// Series charts q.Measure of the events matching q.Filter.
func (s *Service) Series(q SeriesQuery) (Series, error) {
	if !slices.Contains(Measures, q.Measure) {
		return Series{}, fmt.Errorf("measure must be one of %v", Measures)
	}
	if q.GroupBy != "" && !slices.Contains(GroupFields, q.GroupBy) {
		return Series{}, fmt.Errorf("group must be one of %v", GroupFields)
	}
	if q.Top <= 0 {
		q.Top = 5
	}
	since, until, step := q.From.UnixMilli(), q.To.UnixMilli(), q.Step.Milliseconds()
	n := int((until - since + step - 1) / step)
	out := Series{Since: since, Until: until, BucketMs: step, Measure: q.Measure, GroupBy: q.GroupBy}
	durs := durationMeasure(q.Measure)
	typed := len(q.Filter.Types) > 0
	f := q.Filter
	f.SamplingRate = 0
	f.Since = 0

	total := newAcc(n, durs)
	groups := map[string]*acc{}
	var cmp *acc
	off := q.Compare.Milliseconds()
	if off > 0 {
		cmp = newAcc(n, durs)
	}
	visit := func(ev Event) {
		if !counts(q.Measure, ev, typed) || !f.Match(ev) {
			return
		}
		failed := ev.Outcome == "exception" || (ev.Response != nil && ev.Response.Status >= 500)
		if cmp != nil {
			if t := ev.Timestamp + off; t >= since && t < until {
				cmp.add(int((t-since)/step), ev, failed)
			}
		}
		if ev.Timestamp < since || ev.Timestamp >= until {
			return
		}
		i := int((ev.Timestamp - since) / step)
		if i < 0 || i >= n {
			return
		}
		total.add(i, ev, failed)
		if q.GroupBy == "" {
			return
		}
		keys := groupKeys(ev, q.GroupBy)
		if len(keys) == 0 {
			keys = []string{"(none)"}
		}
		for _, k := range keys {
			g := groups[k]
			if g == nil {
				if len(groups) >= maxDistinct {
					k = "(other)"
					g = groups[k]
				}
				if g == nil {
					g = newAcc(n, durs)
					groups[k] = g
				}
			}
			g.add(i, ev, failed)
		}
	}
	from := since
	if off > 0 {
		from = since - off
	}
	for _, app := range q.Apps {
		if err := s.scan(app, from, until, visit); err != nil {
			return out, err
		}
	}
	if cmp != nil {
		l := cmp.line("compare", q.Measure)
		out.Compare, out.CompareMs = &l, off
	}
	if q.GroupBy == "" {
		out.Lines = []SeriesLine{total.line("all", q.Measure)}
		return out, nil
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := groups[keys[i]], groups[keys[j]]
		if a.n != b.n {
			return a.n > b.n
		}
		return keys[i] < keys[j]
	})
	out.Lines = []SeriesLine{}
	var other *acc
	for i, k := range keys {
		if i < q.Top && k != "(other)" {
			out.Lines = append(out.Lines, groups[k].line(k, q.Measure))
			continue
		}
		if other == nil {
			other = newAcc(n, durs)
		}
		other.merge(groups[k])
	}
	if other != nil {
		l := other.line("(other)", q.Measure)
		out.Other = &l
	}
	return out, nil
}
