package telemetry

import (
	"os"
	"path/filepath"
	"sort"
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
	P99Ms     float64 `json:"p99_ms"`
}

// Totals sums a range.
type Totals struct {
	Requests  int     `json:"requests"`
	Errors    int     `json:"errors"`
	Scheduled int     `json:"scheduled"`
	Status5xx int     `json:"status_5xx"`
	P50Ms     float64 `json:"p50_ms"`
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
}

// Metrics counts app's events from now-span to now in buckets of step.
func (s *Service) Metrics(app string, span, step time.Duration) (Metrics, error) {
	return s.MetricsAll([]string{app}, span, step)
}

// MetricsAll counts several apps' events together, with each app's totals
// in Apps.
func (s *Service) MetricsAll(apps []string, span, step time.Duration) (Metrics, error) {
	now := s.Now()
	until := now.UnixMilli()
	since := now.Add(-span).UnixMilli()
	prevSince := since - span.Milliseconds()
	n := int(span / step)
	m := Metrics{Since: since, Until: until, BucketMs: step.Milliseconds(), Buckets: make([]Bucket, n)}
	durs := make([][]float64, n)
	var all, prev []float64
	for i := range m.Buckets {
		m.Buckets[i].T = since + int64(i)*step.Milliseconds()
	}
	perApp := map[string]*Totals{}
	perDurs := map[string][]float64{}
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
			t.P50Ms, t.P99Ms = quantile(perDurs[app], 0.5), quantile(perDurs[app], 0.99)
			m.Apps[app] = *t
		}
	}
	for i := range m.Buckets {
		m.Buckets[i].P50Ms, m.Buckets[i].P99Ms = quantile(durs[i], 0.5), quantile(durs[i], 0.99)
	}
	m.Totals.P50Ms, m.Totals.P99Ms = quantile(all, 0.5), quantile(all, 0.99)
	m.Previous.P50Ms, m.Previous.P99Ms = quantile(prev, 0.5), quantile(prev, 0.99)
	return m, err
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
