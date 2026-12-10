package telemetry

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Service assembles events from Caddy's access log and celld's OTLP export,
// stores them per app and day, and fans them out to live subscribers.
type Service struct {
	Dir       string        // <data>/logs/<app>/<yyyy-mm-dd>.jsonl
	Retention time.Duration // older day files are deleted
	Key       []byte        // derives each app's ingest token
	Now       func() time.Time
	Log       *slog.Logger
	// AppForHost maps a request's Host to its app, for requests that never
	// reached a runtime (so no celld piece names the app).
	AppForHost func(host string) string
	// CronsFor lists an app's cron triggers, shown on scheduled events.
	CronsFor func(app string) []string

	mu      sync.Mutex
	pending map[string]*pending // by trace id
	subs    map[*subscriber]struct{}
	tails   map[string]*Tail
	writeMu sync.Mutex
}

type subscriber struct {
	app    string
	filter Filter
	ch     chan Event
}

// Tail is a `wrangler tail` session.
type Tail struct {
	ID        string    `json:"id"`
	App       string    `json:"-"`
	Filter    Filter    `json:"-"`
	ExpiresAt time.Time `json:"expires_at"`
}

const (
	quiet       = 1200 * time.Millisecond // no new pieces for this long
	maxWait     = 6 * time.Second         // give up on missing pieces
	maxPending  = 20000
	tailTTL     = 6 * time.Hour
	maxLineSize = 1 << 20
)

func (s *Service) init() {
	if s.pending == nil {
		s.pending = map[string]*pending{}
		s.subs = map[*subscriber]struct{}{}
		s.tails = map[string]*Tail{}
	}
}

// Run flushes complete events until ctx ends, and deletes expired files.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	sweep := time.NewTicker(time.Hour)
	defer sweep.Stop()
	s.sweep()
	for {
		select {
		case <-ctx.Done():
			s.flush(true)
			return
		case <-tick.C:
			s.flush(false)
		case <-sweep.C:
			s.sweep()
		}
	}
}

// Token is the bearer token app's runtime sends with its OTLP export.
func (s *Service) Token(app string) string {
	m := hmac.New(sha256.New, s.Key)
	m.Write([]byte("homeflare-otlp:" + app))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// HandleOTLP serves POST /otlp/v1/logs and /otlp/v1/traces, where each
// record's service.name is its app, and /otlp/app/{app}/v1/..., where every
// record is the app's whatever its service.name (workerd names its own
// internal services).
func (s *Service) HandleOTLP(w http.ResponseWriter, r *http.Request) {
	pathApp := r.PathValue("app")
	var body io.Reader = http.MaxBytesReader(w, r.Body, 32<<20)
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer gz.Close()
		body = gz
	}
	b, err := io.ReadAll(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/x-protobuf") {
		http.Error(w, "only OTLP protobuf is supported", http.StatusUnsupportedMediaType)
		return
	}
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	authorized := func(app string) bool {
		return app != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.Token(app))) == 1
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/v1/logs"):
		logs, err := DecodeLogs(b)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for i := range logs {
			if pathApp != "" {
				logs[i].Service = pathApp
			}
			l := logs[i]
			if !authorized(l.Service) {
				http.Error(w, "bad token for service "+l.Service, http.StatusUnauthorized)
				return
			}
		}
		s.addLogs(logs)
	case strings.HasSuffix(r.URL.Path, "/v1/traces"):
		spans, err := DecodeTraces(b)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for i := range spans {
			if pathApp != "" {
				spans[i].Service = pathApp
			}
			sp := spans[i]
			if !authorized(sp.Service) {
				http.Error(w, "bad token for service "+sp.Service, http.StatusUnauthorized)
				return
			}
		}
		s.addSpans(spans)
	default:
		http.NotFound(w, r)
		return
	}
	// An empty ExportLogsServiceResponse / ExportTraceServiceResponse.
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
}

// ServeAccessLog reads Caddy's JSON access log lines from ln (Caddy's
// `output net`), one connection per Caddy logger.
func (s *Service) ServeAccessLog(ctx context.Context, ln net.Listener) {
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() == nil {
				s.Log.Warn("access log listener stopped", "err", err)
			}
			return
		}
		go s.readAccess(c)
	}
}

func (s *Service) readAccess(c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64<<10), maxLineSize)
	for sc.Scan() {
		s.AddAccessLine(sc.Bytes())
	}
}

// AddAccessLine takes one Caddy access log line.
func (s *Service) AddAccessLine(line []byte) {
	var a access
	if err := json.Unmarshal(line, &a); err != nil || a.Request.Method == "" {
		return
	}
	if a.TraceID == "" {
		// Without Caddy's tracing there's nothing to join on; keep the request alone.
		a.TraceID = "caddy-" + randomHex(8)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.piece(a.TraceID)
	p.access = &a
}

func (s *Service) addLogs(logs []LogRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range logs {
		id := l.TraceID
		if id == "" || strings.Trim(id, "0") == "" {
			id = "log-" + l.Service + "-" + randomHex(8)
		}
		p := s.piece(id)
		p.logs = append(p.logs, l)
	}
}

func (s *Service) addSpans(spans []Span) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sp := range spans {
		p := s.piece(sp.TraceID)
		p.spans = append(p.spans, sp)
	}
}

// piece returns the pending trace for id, creating it. Callers hold s.mu.
func (s *Service) piece(id string) *pending {
	s.init()
	now := s.Now().UnixMilli()
	p, ok := s.pending[id]
	if !ok {
		if len(s.pending) >= maxPending {
			s.flushLocked(true)
		}
		p = &pending{first: now}
		s.pending[id] = p
	}
	p.last = now
	return p
}

func (s *Service) flush(all bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLocked(all)
}

// flushLocked emits finished traces. A trace is finished once no piece has
// arrived for `quiet` and it has its celld entry span (or Caddy saw no runtime
// answer), or after maxWait regardless.
func (s *Service) flushLocked(all bool) {
	s.init()
	now := s.Now().UnixMilli()
	var out []Event
	for id, p := range s.pending {
		idle := now - p.last
		age := now - p.first
		ready := all || age >= maxWait.Milliseconds() ||
			(idle >= quiet.Milliseconds() && (p.complete() || (p.access != nil && p.access.Status >= 500) || len(p.spans) == 0 && p.access == nil))
		if !ready {
			continue
		}
		delete(s.pending, id)
		// A trace with only a cell start and no output isn't worth showing.
		if p.access == nil && len(p.logs) == 0 && !p.complete() && !hasError(p.spans) {
			continue
		}
		app := ""
		if p.access != nil && s.AppForHost != nil {
			app = s.AppForHost(hostOnly(p.access.Request.Host))
		}
		ev, ok := p.build(app)
		if !ok {
			continue
		}
		// celld's own calls (such as setting up the cron cell) have no request
		// and no output. Cron and alarm runs show even when they're silent.
		if ev.Request == nil && len(ev.Logs) == 0 && len(ev.Exceptions) == 0 && ev.Type != "scheduled" && ev.Type != "alarm" {
			continue
		}
		if ev.Type == "scheduled" && s.CronsFor != nil {
			ev.Cron = strings.Join(s.CronsFor(ev.App), ", ")
		}
		out = append(out, ev)
	}
	if len(out) == 0 {
		return
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp < out[j].Timestamp })
	for _, ev := range out {
		for sub := range s.subs {
			if (sub.app == "" || sub.app == ev.App) && sub.filter.Match(ev) && sub.filter.sample() {
				select {
				case sub.ch <- ev:
				default: // a slow reader loses events rather than stalling ingest
				}
			}
		}
	}
	go s.store(out)
}

func hasError(spans []Span) bool {
	return slices.ContainsFunc(spans, func(s Span) bool { return s.StatusCode == 2 })
}

func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return h
}

// store appends events to each app's file for their day.
func (s *Service) store(events []Event) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	files := map[string]*os.File{}
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	for _, ev := range events {
		if !validApp(ev.App) {
			continue
		}
		day := time.UnixMilli(ev.Timestamp).UTC().Format("2006-01-02")
		path := filepath.Join(s.Dir, ev.App, day+".jsonl")
		f, ok := files[path]
		if !ok {
			if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
				s.Log.Warn("store logs", "err", err)
				return
			}
			var err error
			f, err = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
			if err != nil {
				s.Log.Warn("store logs", "err", err)
				return
			}
			files[path] = f
		}
		b, _ := json.Marshal(ev)
		_, _ = f.Write(append(b, '\n'))
	}
}

// validApp accepts a Worker name, or ServicePrefix plus a Service hostname.
// Either is used as a directory name, so neither may contain a path
// separator or "..".
func validApp(app string) bool {
	if host, ok := strings.CutPrefix(app, ServicePrefix); ok {
		return host != "" && !strings.ContainsAny(host, `/\`) && !strings.Contains(host, "..") &&
			host[0] != '.' && len(host) <= 253
	}
	return app != "" && !strings.ContainsAny(app, `/\.`) && len(app) <= 63
}

// sweep deletes day files older than the retention.
func (s *Service) sweep() {
	if s.Retention <= 0 {
		return
	}
	cutoff := s.Now().Add(-s.Retention).UTC().Format("2006-01-02")
	apps, _ := os.ReadDir(s.Dir)
	for _, a := range apps {
		days, _ := os.ReadDir(filepath.Join(s.Dir, a.Name()))
		for _, d := range days {
			if day := strings.TrimSuffix(d.Name(), ".jsonl"); day < cutoff {
				_ = os.Remove(filepath.Join(s.Dir, a.Name(), d.Name()))
			}
		}
	}
}

// Query returns app's stored events newest first: up to limit events that
// match f and are older than before (unix ms; 0 means now).
func (s *Service) Query(app string, f Filter, before int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	return s.query(app, f, before, limit)
}

// query is Query without the cap on limit.
func (s *Service) query(app string, f Filter, before int64, limit int) ([]Event, error) {
	if !validApp(app) {
		return nil, errors.New("invalid app name")
	}
	if before <= 0 {
		before = s.Now().UnixMilli() + 1
	}
	dir := filepath.Join(s.Dir, app)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Event{}, nil
	} else if err != nil {
		return nil, err
	}
	var days []string
	lastDay := time.UnixMilli(before).UTC().Format("2006-01-02")
	firstDay := time.UnixMilli(f.Since).UTC().Format("2006-01-02")
	for _, e := range entries {
		if d := strings.TrimSuffix(e.Name(), ".jsonl"); d <= lastDay && d >= firstDay {
			days = append(days, d)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(days)))
	out := []Event{}
	s.writeMu.Lock() // don't read a half-written line
	defer s.writeMu.Unlock()
	for _, day := range days {
		evs, err := readDay(filepath.Join(dir, day+".jsonl"))
		if err != nil {
			return nil, err
		}
		for i := len(evs) - 1; i >= 0; i-- {
			if evs[i].Timestamp < before && f.Match(evs[i]) {
				out = append(out, evs[i])
				if len(out) >= limit {
					return out, nil
				}
			}
		}
	}
	return out, nil
}

// QueryAll is Query across apps, merged newest first.
func (s *Service) QueryAll(apps []string, f Filter, before int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	out := []Event{}
	for _, app := range apps {
		evs, err := s.Query(app, f, before, limit)
		if err != nil {
			return nil, err
		}
		out = append(out, evs...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Timestamp > out[j].Timestamp })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Sorts QuerySorted offers besides newest first.
const (
	SortOldest  = "oldest"
	SortSlowest = "slowest"
)

// maxSorted bounds how many events QuerySorted reads to order them.
const maxSorted = 50000

// QuerySorted is QueryAll in another order: oldest or slowest first, a page
// of limit from offset. It reads every matching event in the window (up to
// maxSorted, the newest of them) to order them.
func (s *Service) QuerySorted(apps []string, f Filter, before int64, order string, offset, limit int) ([]Event, error) {
	if order != SortOldest && order != SortSlowest {
		return s.QueryAll(apps, f, before, limit)
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	all := []Event{}
	for _, app := range apps {
		evs, err := s.query(app, f, before, maxSorted)
		if err != nil {
			return nil, err
		}
		all = append(all, evs...)
	}
	sort.SliceStable(all, func(i, j int) bool {
		if order == SortSlowest && all[i].DurationMs != all[j].DurationMs {
			return all[i].DurationMs > all[j].DurationMs
		}
		if order == SortSlowest {
			return all[i].Timestamp > all[j].Timestamp
		}
		return all[i].Timestamp < all[j].Timestamp
	})
	if offset < 0 || offset >= len(all) {
		return []Event{}, nil
	}
	return all[offset:min(offset+limit, len(all))], nil
}

func readDay(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var evs []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), maxLineSize*4)
	for sc.Scan() {
		var ev Event
		if json.Unmarshal(sc.Bytes(), &ev) == nil {
			evs = append(evs, ev)
		}
	}
	// Events are appended as they complete, so order them by start time.
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].Timestamp < evs[j].Timestamp })
	return evs, sc.Err()
}

// Subscribe streams app's new events that match f until cancel is called;
// app "" streams every app's.
func (s *Service) Subscribe(app string, f Filter) (<-chan Event, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	sub := &subscriber{app: app, filter: f, ch: make(chan Event, 256)}
	s.subs[sub] = struct{}{}
	return sub.ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[sub]; ok {
			delete(s.subs, sub)
			close(sub.ch)
		}
	}
}

// CreateTail starts a `wrangler tail` session.
func (s *Service) CreateTail(app string, f Filter) *Tail {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	now := s.Now()
	for id, t := range s.tails {
		if now.After(t.ExpiresAt) {
			delete(s.tails, id)
		}
	}
	t := &Tail{ID: randomHex(16), App: app, Filter: f, ExpiresAt: now.Add(tailTTL)}
	s.tails[t.ID] = t
	return t
}

// Tails lists app's tail sessions.
func (s *Service) Tails(app string) []Tail {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Tail{}
	for _, t := range s.tails {
		if t.App == app && s.Now().Before(t.ExpiresAt) {
			out = append(out, *t)
		}
	}
	return out
}

// Tail returns a live session by id.
func (s *Service) Tail(id string) (*Tail, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tails[id]
	if !ok || s.Now().After(t.ExpiresAt) {
		return nil, false
	}
	return t, true
}

// DeleteTail ends a session; its WebSocket closes on the next event check.
func (s *Service) DeleteTail(app, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tails[id]
	if !ok || t.App != app {
		return false
	}
	delete(s.tails, id)
	return true
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
