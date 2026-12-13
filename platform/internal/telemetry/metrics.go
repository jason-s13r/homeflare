package telemetry

import (
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Bucket is one time slice of an app's metrics.
type Bucket struct {
	T         int64   `json:"t"` // start, unix milliseconds
	Requests  int     `json:"requests"`
	Status2xx int     `json:"status_2xx"`
	Status3xx int     `json:"status_3xx"`
	Status4xx int     `json:"status_4xx"`
	Status5xx int     `json:"status_5xx"`
	Errors    int     `json:"errors"`    // invocations that threw
	Scheduled int     `json:"scheduled"` // cron runs and alarms
	P50Ms     float64 `json:"p50_ms"`
	P90Ms     float64 `json:"p90_ms"`
	P95Ms     float64 `json:"p95_ms"`
	P99Ms     float64 `json:"p99_ms"`
}

// Totals sums a range.
type Totals struct {
	Requests  int     `json:"requests"`
	Errors    int     `json:"errors"`
	Scheduled int     `json:"scheduled"`
	Status5xx int     `json:"status_5xx"`
	P50Ms     float64 `json:"p50_ms"`
	P90Ms     float64 `json:"p90_ms"`
	P95Ms     float64 `json:"p95_ms"`
	P99Ms     float64 `json:"p99_ms"`
}

// Metrics summarises an app's stored events.
type Metrics struct {
	Since    int64    `json:"since"`
	Until    int64    `json:"until"`
	BucketMs int64    `json:"bucket_ms"`
	Buckets  []Bucket `json:"buckets"`
	Totals   Totals   `json:"totals"`
	// Previous covers the same length of time just before Since, for change.
	Previous Totals `json:"previous"`
	// Apps breaks Totals down by app, when several are counted.
	Apps map[string]Totals `json:"apps,omitempty"`
	// Paths are the busiest request paths in the range, busiest first.
	Paths []PathStat `json:"paths"`
	// Exceptions are the most frequent exceptions in the range.
	Exceptions []ExceptionStat `json:"exceptions"`
}

// PathStat is one request path's traffic in a range.
type PathStat struct {
	App       string  `json:"app"`
	Path      string  `json:"path"`
	Requests  int     `json:"requests"`
	Status4xx int     `json:"status_4xx"`
	Status5xx int     `json:"status_5xx"`
	Errors    int     `json:"errors"`
	P50Ms     float64 `json:"p50_ms"`
	durs      []float64
}

// ExceptionStat is one exception, by name and first message line, in a range.
type ExceptionStat struct {
	App      string `json:"app"`
	Name     string `json:"name"`
	Message  string `json:"message"`
	Count    int    `json:"count"`
	LastSeen int64  `json:"last_seen"` // unix milliseconds
}

const (
	topN = 10
	// maxDistinct bounds the paths and exceptions tracked per range, so a
	// Worker with unbounded paths (ids in URLs) can't exhaust memory; the
	// rest are counted under "(other)".
	maxDistinct = 2000
)

// requestPath is the path of an event's URL, without its query.
func requestPath(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Path != "" {
		return u.Path
	}
	if p, _, _ := strings.Cut(raw, "?"); p != "" {
		return p
	}
	return "/"
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// Metrics counts app's events from now-span to now in buckets of step.
func (s *Service) Metrics(app string, span, step time.Duration) (Metrics, error) {
	return s.MetricsAll([]string{app}, span, step)
}

// MetricsAll counts several apps' events together, with each app's totals
// in Apps.
func (s *Service) MetricsAll(apps []string, span, step time.Duration) (Metrics, error) {
	now := s.Now()
	return s.MetricsRange(apps, now.Add(-span), now, step)
}

// MetricsRange counts apps' events from since to until in buckets of step,
// with the same span before since as Previous.
func (s *Service) MetricsRange(apps []string, from, to time.Time, step time.Duration) (Metrics, error) {
	span := to.Sub(from)
	until := to.UnixMilli()
	since := from.UnixMilli()
	prevSince := since - span.Milliseconds()
	n := int((span + step - 1) / step)
	m := Metrics{Since: since, Until: until, BucketMs: step.Milliseconds(), Buckets: make([]Bucket, n)}
	durs := make([][]float64, n)
	var all, prev []float64
	for i := range m.Buckets {
		m.Buckets[i].T = since + int64(i)*step.Milliseconds()
	}
	perApp := map[string]*Totals{}
	perDurs := map[string][]float64{}
	paths := map[[2]string]*PathStat{}
	excs := map[[3]string]*ExceptionStat{}
	visit := func(ev Event) {
		if ev.Timestamp < since {
			addTotals(&m.Previous, ev)
			if ev.Type == "fetch" {
				prev = append(prev, ev.DurationMs)
			}
			return
		}
		i := int((ev.Timestamp - since) / step.Milliseconds())
		if i < 0 || i >= n {
			return
		}
		b := &m.Buckets[i]
		addTotals(&m.Totals, ev)
		if perApp[ev.App] == nil {
			perApp[ev.App] = &Totals{}
		}
		addTotals(perApp[ev.App], ev)
		if ev.Type == "fetch" {
			perDurs[ev.App] = append(perDurs[ev.App], ev.DurationMs)
		}
		if ev.Outcome == "exception" {
			b.Errors++
		}
		for _, x := range ev.Exceptions {
			k := [3]string{ev.App, x.Name, firstLine(x.Message)}
			if excs[k] == nil {
				if len(excs) >= maxDistinct {
					k = [3]string{ev.App, "(other)", ""}
				}
				if excs[k] == nil {
					excs[k] = &ExceptionStat{App: k[0], Name: k[1], Message: k[2]}
				}
			}
			e := excs[k]
			e.Count++
			e.LastSeen = max(e.LastSeen, ev.Timestamp)
		}
		if ev.Type == "fetch" && ev.Request != nil {
			k := [2]string{ev.App, requestPath(ev.Request.URL)}
			if paths[k] == nil {
				if len(paths) >= maxDistinct {
					k = [2]string{ev.App, "(other)"}
				}
				if paths[k] == nil {
					paths[k] = &PathStat{App: k[0], Path: k[1]}
				}
			}
			p := paths[k]
			p.Requests++
			p.durs = append(p.durs, ev.DurationMs)
			if ev.Outcome == "exception" {
				p.Errors++
			}
			if ev.Response != nil {
				switch st := ev.Response.Status; {
				case st >= 500:
					p.Status5xx++
				case st >= 400:
					p.Status4xx++
				}
			}
		}
		switch ev.Type {
		case "fetch":
			b.Requests++
			durs[i] = append(durs[i], ev.DurationMs)
			all = append(all, ev.DurationMs)
			if ev.Response != nil {
				switch st := ev.Response.Status; {
				case st >= 500:
					b.Status5xx++
				case st >= 400:
					b.Status4xx++
				case st >= 300:
					b.Status3xx++
				default:
					b.Status2xx++
				}
			}
		case "scheduled", "alarm":
			b.Scheduled++
		}
	}
	var err error
	for _, app := range apps {
		if err = s.scan(app, prevSince, until, visit); err != nil {
			break
		}
	}
	if len(apps) > 1 {
		m.Apps = map[string]Totals{}
		for app, t := range perApp {
			t.P50Ms, t.P90Ms, t.P95Ms, t.P99Ms = quantiles(perDurs[app])
			m.Apps[app] = *t
		}
	}
	for i := range m.Buckets {
		b := &m.Buckets[i]
		b.P50Ms, b.P90Ms, b.P95Ms, b.P99Ms = quantiles(durs[i])
	}
	m.Totals.P50Ms, m.Totals.P90Ms, m.Totals.P95Ms, m.Totals.P99Ms = quantiles(all)
	m.Paths = topPaths(paths)
	m.Exceptions = topExceptions(excs)
	m.Previous.P50Ms, m.Previous.P90Ms, m.Previous.P95Ms, m.Previous.P99Ms = quantiles(prev)
	return m, err
}

func topPaths(in map[[2]string]*PathStat) []PathStat {
	out := make([]PathStat, 0, len(in))
	for _, p := range in {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Requests != out[j].Requests {
			return out[i].Requests > out[j].Requests
		}
		return out[i].App+out[i].Path < out[j].App+out[j].Path
	})
	out = out[:min(len(out), topN)]
	for i := range out {
		out[i].P50Ms = quantile(out[i].durs, 0.5)
		out[i].durs = nil
	}
	return out
}

func topExceptions(in map[[3]string]*ExceptionStat) []ExceptionStat {
	out := make([]ExceptionStat, 0, len(in))
	for _, e := range in {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].LastSeen > out[j].LastSeen
	})
	return out[:min(len(out), topN)]
}

func addTotals(t *Totals, ev Event) {
	switch ev.Type {
	case "fetch":
		t.Requests++
		if ev.Response != nil && ev.Response.Status >= 500 {
			t.Status5xx++
		}
	case "scheduled", "alarm":
		t.Scheduled++
	}
	if ev.Outcome == "exception" {
		t.Errors++
	}
}

// quantiles are the 50th, 90th, 95th and 99th percentiles of v.
func quantiles(v []float64) (p50, p90, p95, p99 float64) {
	return quantile(v, 0.5), quantile(v, 0.9), quantile(v, 0.95), quantile(v, 0.99)
}

func quantile(v []float64, q float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	i := int(q * float64(len(v)-1))
	return v[i]
}

// scan calls fn for each stored event of app between since and until.
func (s *Service) scan(app string, since, until int64, fn func(Event)) error {
	first := time.UnixMilli(since).UTC().Format("2006-01-02")
	last := time.UnixMilli(until).UTC().Format("2006-01-02")
	dir := filepath.Join(s.Dir, app)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	for _, e := range entries {
		day := e.Name()
		if len(day) < 10 || day[:10] < first || day[:10] > last {
			continue
		}
		evs, err := readDay(filepath.Join(dir, day))
		if err != nil {
			return err
		}
		for _, ev := range evs {
			if ev.Timestamp >= since && ev.Timestamp < until {
				fn(ev)
			}
		}
	}
	return nil
}

// RequestsByDay counts an app's requests (fetch events) per UTC day
// ("2006-01-02") in [since, until), unix milliseconds.
func (s *Service) RequestsByDay(app string, since, until int64) (map[string]int, error) {
	out := map[string]int{}
	err := s.scan(app, since, until, func(ev Event) {
		if ev.Type == "fetch" {
			out[time.UnixMilli(ev.Timestamp).UTC().Format("2006-01-02")]++
		}
	})
	return out, err
}
