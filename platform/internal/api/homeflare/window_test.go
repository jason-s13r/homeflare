package homeflare

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestWindowOf(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	for _, c := range []struct {
		q    string
		span time.Duration
		step time.Duration
		bad  bool
	}{
		{"", 24 * time.Hour, 30 * time.Minute, false},
		{"range=15m", 15 * time.Minute, 30 * time.Second, false},
		{"range=6h", 6 * time.Hour, 10 * time.Minute, false},
		{"range=30d", 30 * 24 * time.Hour, 12 * time.Hour, false},
		{"since=1799996400000&until=1800000000000", time.Hour, 1 * time.Minute, false},
		{"since=1799996400000", time.Hour, 1 * time.Minute, false},
		{"range=7x", 0, 0, true},
		{"range=0h", 0, 0, true},
		{"since=1800000000000&until=1799996400000", 0, 0, true},
	} {
		w, err := windowOf(httptest.NewRequest("GET", "/x?"+c.q, nil), now, "24h")
		if (err != nil) != c.bad {
			t.Errorf("%q: err %v", c.q, err)
			continue
		}
		if c.bad {
			continue
		}
		if got := w.Until.Sub(w.Since); got != c.span || w.Step != c.step {
			t.Errorf("%q: span %v step %v, want %v %v", c.q, got, w.Step, c.span, c.step)
		}
	}
}
