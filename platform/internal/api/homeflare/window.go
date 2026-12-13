package homeflare

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

// A window is the time range a chart or list covers: ?range=<n>m|h|d (the
// last that long), or ?since=&until= (unix milliseconds) for any range.
type window struct {
	Since, Until time.Time
	Step         time.Duration // a bucket's width, about 60 to the window
}

var rangeRE = regexp.MustCompile(`^(\d{1,4})(m|h|d)$`)

// steps are the bucket widths windows use, smallest first.
var steps = []time.Duration{
	10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute,
	15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 4 * time.Hour,
	6 * time.Hour, 12 * time.Hour, 24 * time.Hour, 2 * 24 * time.Hour, 7 * 24 * time.Hour,
}

// parseRange reads a range like 15m, 6h or 30d.
func parseRange(s string) (time.Duration, bool) {
	m := rangeRE.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1])
	unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}[m[2]]
	d := time.Duration(n) * unit
	return d, d > 0
}

// stepFor is the smallest step that gives at most buckets buckets.
func stepFor(span time.Duration, buckets int) time.Duration {
	for _, s := range steps {
		if span/s <= time.Duration(buckets) {
			return s
		}
	}
	return steps[len(steps)-1]
}

// windowOf reads a request's window; def is the range without one.
func windowOf(r *http.Request, now time.Time, def string) (window, error) {
	q := r.URL.Query()
	if q.Get("since") != "" || q.Get("until") != "" {
		s, err1 := strconv.ParseInt(q.Get("since"), 10, 64)
		u, err2 := strconv.ParseInt(q.Get("until"), 10, 64)
		if q.Get("until") == "" {
			u, err2 = now.UnixMilli(), nil
		}
		if err1 != nil || err2 != nil || s >= u {
			return window{}, errors.New("since and until are unix milliseconds, since before until")
		}
		since, until := time.UnixMilli(s), time.UnixMilli(min(u, now.UnixMilli()))
		if !since.Before(until) {
			return window{}, errors.New("the range is in the future")
		}
		if until.Sub(since) > 366*24*time.Hour {
			return window{}, errors.New("a range is at most a year")
		}
		return window{since, until, stepFor(until.Sub(since), 60)}, nil
	}
	rg := q.Get("range")
	if rg == "" {
		rg = def
	}
	d, ok := parseRange(rg)
	if !ok || d > 366*24*time.Hour {
		return window{}, errors.New("range is a number and m, h or d, like 15m, 6h or 30d, up to a year")
	}
	return window{now.Add(-d), now, stepFor(d, 60)}, nil
}
