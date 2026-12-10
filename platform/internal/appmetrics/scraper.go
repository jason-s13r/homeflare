package appmetrics

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// Every is how often each target is scraped.
	Every = 30 * time.Second
	// keep is how many points a series holds: an hour at Every.
	keep = int(time.Hour / Every)
	// MaxSeries caps the series kept per target, so a chatty exporter
	// can't take the platform's memory.
	MaxSeries = 500
	maxBody   = 8 << 20
)

// Point is a value at a time (unix milliseconds).
type Point [2]float64

// Series is one metric and label set over the last hour. Counters are
// per-second rates; the first scrape of a counter gives no point.
type Series struct {
	Name   string  `json:"name"`
	Labels string  `json:"labels,omitempty"`
	Kind   string  `json:"kind"` // counter (as a rate) | gauge | untyped
	Family string  `json:"family"`
	Points []Point `json:"points"`
	last   float64 // a counter's last raw value
	lastT  int64
	seen   bool
}

// Target is one process's endpoint and what's been scraped from it.
type Target struct {
	URL      string            `json:"url"`
	LastAt   int64             `json:"last_at,omitempty"` // unix milliseconds of the last scrape
	Error    string            `json:"error,omitempty"`   // the last scrape's, if it failed
	Dropped  int               `json:"dropped,omitempty"` // series past MaxSeries, not kept
	Help     map[string]string `json:"help,omitempty"`
	series   map[string]*Series
	inFlight bool
}

// Scraper scrapes the targets Targets returns (process key → URL).
type Scraper struct {
	Targets func() map[string]string
	Client  *http.Client
	Log     *slog.Logger
	// Clock is time.Now unless a test sets it.
	Clock func() time.Time

	mu sync.Mutex
	t  map[string]*Target
}

// Run scrapes every target each Every until ctx ends.
func (s *Scraper) Run(ctx context.Context) {
	if s.Client == nil {
		s.Client = &http.Client{Timeout: 10 * time.Second}
	}
	tick := time.NewTicker(Every)
	defer tick.Stop()
	for {
		s.scrapeAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Now scrapes one target at once (after it's set), not waiting for the tick.
func (s *Scraper) Now(ctx context.Context, key string) {
	if url := s.Targets()[key]; url != "" {
		s.scrape(ctx, key, url)
	}
}

func (s *Scraper) scrapeAll(ctx context.Context) {
	want := s.Targets()
	s.mu.Lock()
	if s.t == nil {
		s.t = map[string]*Target{}
	}
	for k, t := range s.t {
		if want[k] != t.URL { // removed, or pointed elsewhere: start again
			delete(s.t, k)
		}
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for k, url := range want {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.scrape(ctx, k, url)
		}()
	}
	wg.Wait()
}

func (s *Scraper) target(key, url string) *Target {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.t == nil {
		s.t = map[string]*Target{}
	}
	t := s.t[key]
	if t == nil || t.URL != url {
		t = &Target{URL: url, series: map[string]*Series{}}
		s.t[key] = t
	}
	return t
}

func (s *Scraper) scrape(ctx context.Context, key, url string) {
	t := s.target(key, url)
	s.mu.Lock()
	if t.inFlight {
		s.mu.Unlock()
		return
	}
	t.inFlight = true
	s.mu.Unlock()
	samples, help, err := s.fetch(ctx, url)
	clock := s.Clock
	if clock == nil {
		clock = time.Now
	}
	now := clock().UnixMilli()

	s.mu.Lock()
	defer s.mu.Unlock()
	t.inFlight = false
	t.LastAt = now
	if err != nil {
		t.Error = err.Error()
		return
	}
	t.Error, t.Help = "", help
	dropped := 0
	for _, m := range samples {
		id := m.name + m.labels
		sr := t.series[id]
		if sr == nil {
			if len(t.series) >= MaxSeries {
				dropped++
				continue
			}
			sr = &Series{Name: m.name, Labels: m.labels, Kind: m.kind, Family: m.family}
			t.series[id] = sr
		}
		v := m.value
		if sr.Kind == "counter" {
			prev, prevT, seen := sr.last, sr.lastT, sr.seen
			sr.last, sr.lastT, sr.seen = m.value, now, true
			if !seen || now <= prevT || m.value < prev { // first scrape, or a restart reset it
				continue
			}
			v = (m.value - prev) / (float64(now-prevT) / 1000)
		}
		sr.Points = append(sr.Points, Point{float64(now), v})
		if len(sr.Points) > keep {
			sr.Points = sr.Points[len(sr.Points)-keep:]
		}
	}
	t.Dropped = dropped
}

func (s *Scraper) fetch(ctx context.Context, url string) ([]sample, map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	// The text format: every exporter serves it.
	req.Header.Set("Accept", "text/plain;version=0.0.4")
	res, err := s.Client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("%s answered %s", url, res.Status)
	}
	samples, help := parse(io.LimitReader(res.Body, maxBody))
	if len(samples) == 0 {
		return nil, nil, fmt.Errorf("%s served no Prometheus metrics", url)
	}
	return samples, help, nil
}

// View is a target's state and series, for the API.
type View struct {
	Target
	Series []Series `json:"series"`
}

// Get returns what's been scraped for a process, or ok false if it has no
// endpoint yet scraped.
func (s *Scraper) Get(key string) (View, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.t[key]
	if t == nil {
		return View{}, false
	}
	v := View{Target: Target{URL: t.URL, LastAt: t.LastAt, Error: t.Error, Dropped: t.Dropped, Help: t.Help}}
	for _, sr := range t.series {
		c := *sr
		c.Points = append([]Point(nil), sr.Points...)
		v.Series = append(v.Series, c)
	}
	sort.Slice(v.Series, func(i, j int) bool {
		a, b := v.Series[i], v.Series[j]
		return a.Name < b.Name || (a.Name == b.Name && a.Labels < b.Labels)
	})
	return v, true
}

// ValidURL checks an endpoint someone set: http or https, with a host.
func ValidURL(u string) error {
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return fmt.Errorf("the metrics URL must start with http:// or https://")
	}
	if len(strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")) < 1 {
		return fmt.Errorf("the metrics URL needs a host")
	}
	return nil
}
