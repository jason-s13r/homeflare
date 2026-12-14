package telemetry

import (
	"testing"
	"time"
)

func TestSeries(t *testing.T) {
	s, c := newTestService(t)
	now := c.t.UnixMilli()
	ev := func(ago time.Duration, path string, status int, ms float64) Event {
		out := "ok"
		if status >= 500 {
			out = "exception"
		}
		return Event{ID: randomHex(4), App: "a", Type: "fetch", Outcome: out, Timestamp: now - ago.Milliseconds(),
			Request: &Request{Method: "GET", URL: "https://a.example" + path}, Response: &Response{Status: status}, DurationMs: ms}
	}
	s.store([]Event{
		ev(50*time.Minute, "/a", 200, 10), ev(50*time.Minute, "/a", 500, 30), ev(5*time.Minute, "/a", 200, 20),
		ev(20*time.Minute, "/b", 200, 1), ev(20*time.Minute, "/c", 200, 1),
		ev(time.Hour+5*time.Minute, "/a", 200, 1), // the hour before: compared
		{ID: "cron", App: "a", Type: "scheduled", Outcome: "ok", Timestamp: now - 10*time.Minute.Milliseconds()},
	})
	q := SeriesQuery{Apps: []string{"a"}, From: c.t.Add(-time.Hour), To: c.t, Step: 10 * time.Minute, Measure: "requests", GroupBy: "path", Top: 2, Compare: time.Hour}
	got, err := s.Series(q)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 2 || got.Lines[0].Key != "/a" || got.Lines[0].Total != 3 || got.Lines[0].Points[1] != 2 || got.Lines[0].Points[5] != 1 {
		t.Fatalf("lines %+v", got.Lines)
	}
	if got.Other == nil || got.Other.Total != 1 {
		t.Fatalf("other %+v", got.Other)
	}
	if got.Compare == nil || got.Compare.Total != 1 || got.Compare.Points[5] != 1 || got.CompareMs != time.Hour.Milliseconds() {
		t.Fatalf("compare %+v", got.Compare)
	}

	q.Measure, q.GroupBy, q.Compare = "error_rate", "", 0
	if got, _ = s.Series(q); int(got.Lines[0].Total) != 16 || got.Lines[0].Points[1] != 50 {
		t.Fatalf("error rate %+v", got.Lines)
	}
	q.Measure = "p99"
	if got, _ = s.Series(q); got.Lines[0].Total != 20 && got.Lines[0].Total != 30 {
		t.Fatalf("p99 %+v", got.Lines)
	}
	q.Measure, q.Filter = "requests", Filter{Statuses: []string{"5xx"}}
	if got, _ = s.Series(q); got.Lines[0].Total != 1 {
		t.Fatalf("filtered %+v", got.Lines)
	}
	q.Measure, q.Filter = "scheduled", Filter{}
	if got, _ = s.Series(q); got.Lines[0].Total != 1 {
		t.Fatalf("scheduled %+v", got.Lines)
	}
	if _, err := s.Series(SeriesQuery{Measure: "nope"}); err == nil {
		t.Fatal("bad measure accepted")
	}
}
