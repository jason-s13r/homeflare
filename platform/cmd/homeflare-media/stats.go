package main

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// stats are the service's counters since it started, and its latest jobs,
// for the Dashboard's Media Transformations page (GET /stats).
type stats struct {
	mu      sync.Mutex
	started time.Time
	modes   map[string]*modeStats
	recent  []jobRecord // newest last, at most recentJobs
	running int
}

const recentJobs = 50

type modeStats struct {
	Jobs     int   `json:"jobs"`
	Failures int   `json:"failures"`
	BytesIn  int64 `json:"bytes_in"`
	BytesOut int64 `json:"bytes_out"`
	TotalMs  int64 `json:"total_ms"`
}

type jobRecord struct {
	At       time.Time `json:"at"`
	Mode     string    `json:"mode"`
	Format   string    `json:"format,omitempty"`
	Width    int       `json:"width,omitempty"`
	Height   int       `json:"height,omitempty"`
	BytesIn  int64     `json:"bytes_in"`
	BytesOut int64     `json:"bytes_out"`
	Ms       int64     `json:"ms"`
	Code     int       `json:"code,omitempty"` // the error code, when it failed
	Error    string    `json:"error,omitempty"`
}

func newStats() *stats {
	return &stats{started: time.Now(), modes: map[string]*modeStats{}}
}

func (s *stats) begin() {
	s.mu.Lock()
	s.running++
	s.mu.Unlock()
}

func (s *stats) end() {
	s.mu.Lock()
	s.running--
	s.mu.Unlock()
}

func (s *stats) record(rec jobRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mode := rec.Mode
	if mode == "" {
		mode = "invalid"
	}
	m := s.modes[mode]
	if m == nil {
		m = &modeStats{}
		s.modes[mode] = m
	}
	m.Jobs++
	if rec.Error != "" {
		m.Failures++
	}
	m.BytesIn += rec.BytesIn
	m.BytesOut += rec.BytesOut
	m.TotalMs += rec.Ms
	s.recent = append(s.recent, rec)
	if len(s.recent) > recentJobs {
		s.recent = s.recent[len(s.recent)-recentJobs:]
	}
}

func (srv *server) serveStats(w http.ResponseWriter, _ *http.Request) {
	s := srv.stats
	s.mu.Lock()
	recent := make([]jobRecord, len(s.recent))
	for i, rec := range s.recent { // newest first
		recent[len(s.recent)-1-i] = rec
	}
	modes := map[string]modeStats{}
	for k, v := range s.modes {
		modes[k] = *v
	}
	out := map[string]any{
		"started": s.started.UTC(),
		"running": s.running,
		"modes":   modes,
		"recent":  recent,
		"settings": map[string]any{
			"max_input_mb": srv.maxInput >> 20,
			"concurrency":  cap(srv.slots),
			"timeout_s":    int(srv.timeout / time.Second),
			"max_output_s": maxDuration,
		},
	}
	s.mu.Unlock()
	w.Header().Set("content-type", "application/json")
	json.NewEncoder(w).Encode(out)
}
