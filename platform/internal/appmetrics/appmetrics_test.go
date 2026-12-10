package appmetrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const text = `# HELP pg_up Whether the last scrape of Postgres worked.
# TYPE pg_up gauge
pg_up 1
# TYPE http_requests_total counter
http_requests_total{method="GET",code="200"} 10
http_requests_total{code="500",method="GET"} 2
# TYPE req_seconds histogram
req_seconds_bucket{le="0.1"} 4
req_seconds_bucket{le="+Inf"} 5
req_seconds_sum 0.7
req_seconds_count 5
# TYPE rpc summary
rpc{quantile="0.5"} 0.2
rpc_count 3
weird{a="x,y}",b="1"} 3
nan_one NaN
`

func TestParse(t *testing.T) {
	got, help := parse(strings.NewReader(text))
	byID := map[string]sample{}
	for _, s := range got {
		byID[s.name+s.labels] = s
	}
	if help["pg_up"] == "" {
		t.Error("help not kept")
	}
	if s := byID["pg_up"]; s.kind != "gauge" || s.value != 1 {
		t.Errorf("pg_up: %+v", s)
	}
	// Labels in any order make the same series.
	if s, ok := byID[`http_requests_total{code="500",method="GET"}`]; !ok || s.kind != "counter" {
		t.Errorf("canonical labels: %v", byID)
	}
	if _, ok := byID[`req_seconds_bucket{le="0.1"}`]; ok {
		t.Error("histogram bucket kept")
	}
	if s := byID["req_seconds_count"]; s.kind != "counter" || s.family != "req_seconds" {
		t.Errorf("histogram count: %+v", s)
	}
	if _, ok := byID[`rpc{quantile="0.5"}`]; ok {
		t.Error("summary quantile kept")
	}
	if s, ok := byID[`weird{a="x,y}",b="1"}`]; !ok || s.value != 3 {
		t.Errorf("quoted brace and comma: %v", byID)
	}
	if _, ok := byID["nan_one"]; ok {
		t.Error("NaN kept")
	}
}

func TestScrapeRates(t *testing.T) {
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := n.Add(1)
		_, _ = w.Write([]byte("# TYPE hits_total counter\nhits_total " + map[int64]string{1: "100", 2: "160", 3: "5"}[c] + "\n# TYPE temp gauge\ntemp 21.5\n"))
	}))
	defer srv.Close()
	at := time.Unix(1000, 0)
	s := &Scraper{Targets: func() map[string]string { return map[string]string{"container:x": srv.URL} }, Client: srv.Client(),
		Clock: func() time.Time { return at }}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		s.scrapeAll(ctx)
		at = at.Add(Every)
	}
	v, ok := s.Get("container:x")
	if !ok || v.Error != "" {
		t.Fatalf("get: %v %+v", ok, v)
	}
	for _, sr := range v.Series {
		switch sr.Name {
		case "hits_total":
			// First scrape: no rate. Second: a positive rate. Third: the
			// counter reset (a restart), so no point.
			if len(sr.Points) != 1 || sr.Points[0][1] != 2 { // 60 more in 30s
				t.Errorf("counter points: %v", sr.Points)
			}
		case "temp":
			if len(sr.Points) != 3 || sr.Points[2][1] != 21.5 {
				t.Errorf("gauge points: %v", sr.Points)
			}
		}
	}
}

func TestMaxSeries(t *testing.T) {
	var b strings.Builder
	for i := 0; i < MaxSeries+20; i++ {
		b.WriteString("g{i=\"")
		b.WriteString(strings.Repeat("x", i%7) + string(rune('a'+i%26)) + itoa(i))
		b.WriteString("\"} 1\n")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(b.String())) }))
	defer srv.Close()
	s := &Scraper{Targets: func() map[string]string { return map[string]string{"k": srv.URL} }, Client: srv.Client()}
	s.scrapeAll(context.Background())
	v, _ := s.Get("k")
	if len(v.Series) != MaxSeries || v.Dropped != 20 {
		t.Fatalf("kept %d dropped %d", len(v.Series), v.Dropped)
	}
}

func itoa(i int) string {
	return strings.TrimSpace(strings.Repeat(" ", 0) + string(rune('0'+i/100%10)) + string(rune('0'+i/10%10)) + string(rune('0'+i%10)))
}
