package telemetry

import (
	"bufio"
	"encoding/base64"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The fixtures are real exports: celld 0.6.3 behind Caddy 2.10 with tracing,
// for GET /hi (200, console output) and GET /boom (throws), plus a cron run.

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestService(t *testing.T) (*Service, *clock) {
	c := &clock{t: time.Unix(1796182620, 0)}
	return &Service{
		Dir: t.TempDir(), Retention: 7 * 24 * time.Hour, Key: []byte("k"), Now: c.now,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		CronsFor: func(string) []string { return []string{"* * * * *"} },
	}, c
}

func TestDecode(t *testing.T) {
	spans, err := DecodeTraces(read(t, "traces.pb"))
	if err != nil || len(spans) != 2 {
		t.Fatalf("spans: %d %v", len(spans), err)
	}
	boom := spans[1]
	if boom.Service != "otelapp" || boom.Name != "celld.fetch" || boom.StatusCode != 2 ||
		!strings.Contains(boom.StatusMessage, "kaboom") || boom.Attrs["celld.parent_remote"] != "true" || len(boom.TraceID) != 32 {
		t.Fatalf("boom span: %+v", boom)
	}
	logs, err := DecodeLogs(read(t, "logs.pb"))
	if err != nil || len(logs) == 0 || logs[0].Service != "otelapp" || !strings.HasPrefix(logs[0].Body, "hello /hi") {
		t.Fatalf("logs: %+v %v", logs, err)
	}
	if _, err := DecodeLogs([]byte{0x0a, 0x05, 0x01}); err == nil {
		t.Fatal("truncated message decoded")
	}
}

func TestParseException(t *testing.T) {
	ex := parseException("rejected: TypeError: x is not a function [at fetch (worker.js:3:9)]", 5)
	if ex.Name != "TypeError" || ex.Message != "x is not a function" || ex.Stack != "    at fetch (worker.js:3:9)" {
		t.Fatalf("%+v", ex)
	}
	if ex := parseException("timed out", 5); ex.Name != "Error" || ex.Message != "timed out" {
		t.Fatalf("%+v", ex)
	}
}

func ingest(t *testing.T, s *Service, files ...string) {
	t.Helper()
	for _, f := range files {
		b := read(t, f)
		switch {
		case strings.HasSuffix(f, ".json"):
			s.AddAccessLine(b)
		case strings.Contains(f, "traces"):
			spans, _ := DecodeTraces(b)
			s.addSpans(spans)
		default:
			logs, _ := DecodeLogs(b)
			s.addLogs(logs)
		}
	}
}

func TestAssembleStoreQuery(t *testing.T) {
	s, c := newTestService(t)
	live, cancel := s.Subscribe("otelapp", Filter{Outcomes: []string{"exception"}})
	defer cancel()

	ingest(t, s, "access.json", "access-boom.json", "traces.pb", "logs.pb", "cron-traces.pb", "cron-logs.pb")
	s.flush(false)
	if n := len(s.pending); n != 3 {
		t.Fatalf("flushed before the quiet period: %d pending", n)
	}
	c.t = c.t.Add(2 * time.Second)
	s.flush(false)
	if n := len(s.pending); n != 0 {
		t.Fatalf("%d still pending", n)
	}

	select {
	case ev := <-live:
		if ev.Request == nil || !strings.HasSuffix(ev.Request.URL, "/boom") || ev.Response.Status != 500 ||
			len(ev.Exceptions) != 1 || ev.Exceptions[0].Message != "kaboom" {
			t.Fatalf("live event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("no live event")
	}
	select {
	case ev := <-live:
		t.Fatalf("filter let through %+v", ev)
	default:
	}

	var events []Event
	for range 50 { // storing happens in the background
		events, _ = s.Query("otelapp", Filter{}, 0, 10)
		if len(events) == 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(events) != 3 {
		t.Fatalf("stored %d events", len(events))
	}
	cron := events[0]
	if cron.Type != "scheduled" || cron.Cron != "* * * * *" || len(cron.Logs) != 1 || cron.Request != nil {
		t.Fatalf("newest should be the cron run: %+v", cron)
	}
	hi := events[2]
	if hi.Request.Method != "GET" || hi.Request.URL != "http://127.0.0.1:8091/hi?x=1" || hi.Outcome != "ok" ||
		hi.Logs[0].Level != "log" || hi.Request.Headers["user-agent"] == "" {
		t.Fatalf("hi: %+v", hi)
	}
	if len(hi.Spans) != 2 || !strings.HasPrefix(hi.Spans[0].Name, "caddy GET") || hi.Spans[1].Name != "celld.fetch" ||
		hi.Spans[1].Parent != hi.Spans[0].ID || hi.Spans[1].Start < hi.Spans[0].Start || hi.Spans[1].Attrs["celld.parent_remote"] != "" {
		t.Fatalf("hi trace: %+v", hi.Spans)
	}
	if boom := events[1]; len(boom.Spans) != 2 || boom.Spans[0].Error != "500" || boom.Spans[1].Error == "" {
		t.Fatalf("boom trace: %+v", boom.Spans)
	}
	if got, _ := s.Query("otelapp", Filter{Query: "KABOOM"}, 0, 10); len(got) != 1 {
		t.Fatalf("search: %d", len(got))
	}
	if got, _ := s.Query("otelapp", Filter{}, cron.Timestamp, 10); len(got) != 2 {
		t.Fatalf("paging: %d", len(got))
	}
	if _, err := s.Query("../etc", Filter{}, 0, 10); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestOTLPAuth(t *testing.T) {
	s, _ := newTestService(t)
	post := func(path, token string, body []byte) int {
		r := httptest.NewRequest("POST", path, strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/x-protobuf")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.HandleOTLP(w, r)
		return w.Code
	}
	if code := post("/otlp/v1/logs", s.Token("other"), read(t, "logs.pb")); code != http.StatusUnauthorized {
		t.Fatalf("another app's token: %d", code)
	}
	if code := post("/otlp/v1/traces", s.Token("otelapp"), read(t, "traces.pb")); code != http.StatusOK {
		t.Fatalf("right token: %d", code)
	}
	if len(s.pending) != 2 {
		t.Fatalf("pending: %d", len(s.pending))
	}
}

func TestCloudflareFilters(t *testing.T) {
	f, err := ParseCloudflareFilters([]byte(`{"filters":[{"outcome":["exception","exceededCpu","unknown"]},{"method":["POST"]},{"query":"boom"},{"header":{"key":"X-Id","query":"7"}},{"sampling_rate":0.5}]}`))
	if err != nil || len(f.Outcomes) != 2 || f.Methods[0] != "POST" || f.Query != "boom" || f.HeaderKey != "X-Id" || f.SamplingRate != 0.5 {
		t.Fatalf("%+v %v", f, err)
	}
	ev := Event{Outcome: "exception", Request: &Request{Method: "POST", URL: "https://a/boom", Headers: map[string]string{"x-id": "17"}}}
	if !f.Match(ev) {
		t.Fatal("should match")
	}
	ev.Request.Method = "GET"
	if f.Match(ev) {
		t.Fatal("method filter ignored")
	}
}

func TestTailWebSocket(t *testing.T) {
	s, _ := newTestService(t)
	tail := s.CreateTail("otelapp", Filter{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.ServeTail(w, r, strings.TrimPrefix(r.URL.Path, "/"))
	}))
	defer srv.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	conn.Write([]byte("GET /" + tail.ID + " HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: trace-v1\r\n\r\n"))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Protocol") != "trace-v1" {
		t.Fatalf("handshake: %v %+v", err, resp)
	}
	// A masked ping from the client gets a pong.
	conn.Write([]byte{0x89, 0x80, 1, 2, 3, 4})
	if b, _ := br.ReadByte(); b != 0x8a {
		t.Fatalf("expected pong, got %x", b)
	}
	br.ReadByte()

	for range 100 { // wait for the subscription
		s.mu.Lock()
		n := len(s.subs)
		s.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	ingest(t, s, "access-boom.json", "traces.pb")
	s.flush(true)
	h := make([]byte, 4)
	if _, err := io.ReadFull(br, h); err != nil || h[0] != 0x81 || h[1] != 126 {
		t.Fatalf("frame header %x %v", h, err)
	}
	msg := make([]byte, int(h[2])<<8|int(h[3]))
	io.ReadFull(br, msg)
	if !strings.Contains(string(msg), `"outcome":"exception"`) || !strings.Contains(string(msg), `"scriptName":"otelapp"`) {
		t.Fatalf("message: %s", msg)
	}
	waitStored(t, s, "otelapp")
}

// waitStored waits for flush's background write of app's events, so the
// test's temporary directory isn't removed while it's being written.
func waitStored(t *testing.T, s *Service, app string) {
	t.Helper()
	for range 200 {
		if files, _ := filepath.Glob(filepath.Join(s.Dir, app, "*.jsonl")); len(files) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.writeMu.Lock() // a write in progress finishes first
	s.writeMu.Unlock()
}

func TestMetrics(t *testing.T) {
	s, c := newTestService(t)
	now := c.t.UnixMilli()
	ev := func(ago time.Duration, status int, outcome string, ms float64) Event {
		return Event{ID: randomHex(4), App: "a", Type: "fetch", Outcome: outcome, Timestamp: now - ago.Milliseconds(),
			Request: &Request{Method: "GET"}, Response: &Response{Status: status}, DurationMs: ms}
	}
	s.store([]Event{
		ev(30*time.Minute, 200, "ok", 5), ev(30*time.Minute, 404, "ok", 1), ev(10*time.Minute, 500, "exception", 50),
		ev(90*time.Minute, 200, "ok", 3), // previous hour
		{ID: "c", App: "a", Type: "scheduled", Outcome: "ok", Timestamp: now - 5*time.Minute.Milliseconds()},
	})
	m, err := s.Metrics("a", time.Hour, 10*time.Minute)
	if err != nil || len(m.Buckets) != 6 {
		t.Fatalf("%+v %v", m, err)
	}
	if m.Totals.Requests != 3 || m.Totals.Errors != 1 || m.Totals.Scheduled != 1 || m.Totals.Status5xx != 1 || m.Previous.Requests != 1 {
		t.Fatalf("totals %+v previous %+v", m.Totals, m.Previous)
	}
	b := m.Buckets[3] // 30-20 minutes ago
	if b.Status2xx != 1 || b.Status4xx != 1 || b.P99Ms != 1 && b.P99Ms != 5 {
		t.Fatalf("bucket %+v", b)
	}
	if m.Totals.P50Ms != 5 {
		t.Fatalf("p50 %v", m.Totals.P50Ms)
	}
}

func TestMetricsTopPathsAndExceptions(t *testing.T) {
	s, c := newTestService(t)
	now := c.t.UnixMilli()
	ev := func(url string, status int, exc string) Event {
		e := Event{ID: randomHex(4), App: "a", Type: "fetch", Outcome: "ok", Timestamp: now - 10*time.Minute.Milliseconds(),
			Request: &Request{Method: "GET", URL: url}, Response: &Response{Status: status}, DurationMs: 4}
		if exc != "" {
			e.Outcome = "exception"
			e.Exceptions = []Exception{{Name: "TypeError", Message: exc + "\n    at line 2"}}
		}
		return e
	}
	s.store([]Event{
		ev("https://a.example/api?x=1", 200, ""), ev("https://a.example/api?x=2", 500, "boom"),
		ev("https://a.example/", 404, ""), ev("https://a.example/api", 500, "boom"),
	})
	m, err := s.Metrics("a", time.Hour, 10*time.Minute)
	if err != nil || len(m.Paths) != 2 {
		t.Fatalf("paths %+v %v", m.Paths, err)
	}
	if p := m.Paths[0]; p.Path != "/api" || p.Requests != 3 || p.Status5xx != 2 || p.Errors != 2 || p.P50Ms != 4 {
		t.Fatalf("top path %+v", p)
	}
	if p := m.Paths[1]; p.Path != "/" || p.Status4xx != 1 {
		t.Fatalf("second path %+v", p)
	}
	if len(m.Exceptions) != 1 || m.Exceptions[0].Count != 2 || m.Exceptions[0].Message != "boom" {
		t.Fatalf("exceptions %+v", m.Exceptions)
	}
}

func TestMetricsAndQueryAcrossApps(t *testing.T) {
	s, c := newTestService(t)
	now := c.t.UnixMilli()
	ev := func(app string, ago time.Duration, status int) Event {
		return Event{ID: randomHex(4), App: app, Type: "fetch", Outcome: "ok", Timestamp: now - ago.Milliseconds(),
			Request: &Request{Method: "GET"}, Response: &Response{Status: status}, DurationMs: 2}
	}
	s.store([]Event{ev("a", 30*time.Minute, 200), ev("a", 20*time.Minute, 500), ev("b", 10*time.Minute, 200)})
	m, err := s.MetricsAll([]string{"a", "b", "missing"}, time.Hour, 10*time.Minute)
	if err != nil || m.Totals.Requests != 3 || m.Apps["a"].Requests != 2 || m.Apps["b"].Requests != 1 || m.Apps["a"].Status5xx != 1 {
		t.Fatalf("MetricsAll = %+v, %v", m, err)
	}
	evs, err := s.QueryAll([]string{"a", "b"}, Filter{}, 0, 2)
	if err != nil || len(evs) != 2 || evs[0].App != "b" || evs[1].App != "a" {
		t.Fatalf("QueryAll = %+v, %v", evs, err)
	}
}

func TestIssuesGroupsByNormalizedMessageAndFrame(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	s := &Service{Dir: t.TempDir(), Now: func() time.Time { return now }}
	ev := func(id, msg, stack, path string, status int) Event {
		e := Event{ID: id, App: "a", Timestamp: now.Add(-time.Minute).UnixMilli(), Type: "fetch",
			Request: &Request{Method: "GET", URL: "https://a.test" + path}, Response: &Response{Status: status}}
		if msg != "" {
			e.Outcome = "exception"
			e.Exceptions = []Exception{{Name: "Error", Message: msg, Stack: stack}}
		}
		return e
	}
	s.store([]Event{
		ev("1", "storage.sync: RunnerContainer:e63c61ffc67a9a262a8296b7a87c4aee", "    at Object.fetch (index.js:10:3)", "/x", 500),
		ev("2", "storage.sync: RunnerContainer:a14117a0fcd496d618511c8482d88061", "    at Object.fetch (index.js:12:9)", "/y", 500),
		ev("3", "", "", "/api/1234567", 502),
		ev("4", "", "", "/.env", 404),
	})
	is, err := s.Issues("a", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, i := range is.Issues {
		got[i.Kind+" "+i.Title+" "+i.Frame] = i.Count
	}
	want := map[string]int{
		"exception storage.sync: RunnerContainer:… Object.fetch (index.js)": 2,
		"status 502 Bad Gateway · GET /api/… ":                              1,
		"scan Potential vulnerability scan · secret-files · low risk ":      1,
	}
	if len(got) != len(want) {
		t.Fatalf("issues = %v", got)
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%q = %d, want %d (all: %v)", k, got[k], n, got)
		}
	}
	// The logs filter finds an issue's events by its id.
	for _, i := range is.Issues {
		if i.Kind == "exception" && !(Filter{Issue: i.ID}).Match(ev("9", "storage.sync: RunnerContainer:ffff0000ffff0000ffff", "    at Object.fetch (index.js:99:1)", "/z", 500)) {
			t.Error("Filter{Issue} doesn't match another event of the issue")
		}
	}
}

func TestStatsHistogramAndGroups(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	s := &Service{Dir: t.TempDir(), Now: func() time.Time { return now }}
	ev := func(id string, ago time.Duration, path string, status int) Event {
		return Event{ID: id, App: "a", Timestamp: now.Add(-ago).UnixMilli(), Type: "fetch", Outcome: "ok", DurationMs: 5,
			Request: &Request{Method: "GET", URL: "https://a.test" + path}, Response: &Response{Status: status}}
	}
	s.store([]Event{ev("1", time.Minute, "/x", 200), ev("2", 2*time.Minute, "/x", 502), ev("3", 50*time.Minute, "/y", 200), ev("4", 2*time.Hour, "/y", 200)})
	since := now.Add(-time.Hour).UnixMilli()
	st, err := s.Stats([]string{"a"}, Filter{}, since, now.UnixMilli()+1, "path")
	if err != nil {
		t.Fatal(err)
	}
	if st.Total.Events != 3 || st.Total.Errors != 1 {
		t.Errorf("total = %+v, want 3 events, 1 error", st.Total)
	}
	if len(st.Groups) != 2 || st.Groups[0].Key != "/x" || st.Groups[0].Events != 2 || st.Groups[0].Errors != 1 {
		t.Errorf("groups = %+v", st.Groups)
	}
	n := 0
	for _, b := range st.Buckets {
		n += b.Events
	}
	if n != 3 {
		t.Errorf("buckets hold %d events, want 3", n)
	}
	st, _ = s.Stats([]string{"a"}, Filter{Where: []Where{{Field: "status", Value: "502", Not: true}}}, since, now.UnixMilli()+1, "")
	if st.Total.Events != 2 {
		t.Errorf("where status!=502: %d events, want 2", st.Total.Events)
	}
}

func TestQuerySortedAndStatusFilter(t *testing.T) {
	s, c := newTestService(t)
	now := c.t.UnixMilli()
	ev := func(id string, ago time.Duration, status int, ms float64) Event {
		return Event{ID: id, App: "a", Type: "fetch", Outcome: "ok", Timestamp: now - ago.Milliseconds(),
			Request: &Request{Method: "GET"}, Response: &Response{Status: status}, DurationMs: ms}
	}
	s.store([]Event{ev("old", 30*time.Minute, 200, 5), ev("slow", 20*time.Minute, 404, 900), ev("new", 10*time.Minute, 503, 1)})
	ids := func(evs []Event) string {
		var out []string
		for _, e := range evs {
			out = append(out, e.ID)
		}
		return strings.Join(out, ",")
	}
	for _, tc := range []struct {
		order  string
		f      Filter
		offset int
		want   string
	}{
		{"", Filter{}, 0, "new,slow,old"},
		{SortOldest, Filter{}, 0, "old,slow,new"},
		{SortSlowest, Filter{}, 0, "slow,old,new"},
		{SortSlowest, Filter{}, 1, "old,new"},
		{SortOldest, Filter{Statuses: []string{"4xx", "503"}}, 0, "slow,new"},
		{"", Filter{MinMs: 5}, 0, "slow,old"},
	} {
		evs, err := s.QuerySorted([]string{"a"}, tc.f, 0, tc.order, tc.offset, 10)
		if got := ids(evs); err != nil || got != tc.want {
			t.Errorf("%q %+v offset %d = %s, %v; want %s", tc.order, tc.f, tc.offset, got, err, tc.want)
		}
	}
}
