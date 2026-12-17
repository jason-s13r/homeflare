// Package usage keeps Workers' usage per UTC day (requests, D1 rows, KV
// and R2 operations) and reports it against Cloudflare's plan tiers, so
// Homeflare can say whether an account's Workers would fit a tier. The
// tiers are a guide, never enforced: Homeflare's own limits are runaway
// guards far above them.
package usage

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Metrics are what's counted, in the order reports show them.
var Metrics = []string{
	"requests", "d1_rows_read", "d1_rows_written", "d1_queries",
	"kv_reads", "kv_writes", "kv_deletes", "kv_lists", "r2_class_a", "r2_class_b",
}

// Counts are one app's metrics for one day.
type Counts map[string]float64

// Store keeps daily counts per app, one file per month (<Dir>/YYYY-MM.json:
// day -> app -> counts).
type Store struct {
	Dir string
	Now func() time.Time

	mu     sync.Mutex
	months map[string]map[string]map[string]Counts
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) month(m string) (map[string]map[string]Counts, error) {
	if s.months == nil {
		s.months = map[string]map[string]map[string]Counts{}
	}
	if days, ok := s.months[m]; ok {
		return days, nil
	}
	days := map[string]map[string]Counts{}
	if !ValidMonth(m) {
		return nil, fmt.Errorf("%q isn't a month (YYYY-MM)", m)
	}
	b, err := os.ReadFile(filepath.Join(s.Dir, m+".json"))
	if err == nil {
		if err := json.Unmarshal(b, &days); err != nil {
			return nil, fmt.Errorf("usage %s: %w", m, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s.months[m] = days
	return days, nil
}

// Add adds counts to today's, per app, and saves the month.
func (s *Store) Add(apps map[string]Counts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	m, day := now.Format("2006-01"), now.Format("2006-01-02")
	days, err := s.month(m)
	if err != nil {
		return err
	}
	if days[day] == nil {
		days[day] = map[string]Counts{}
	}
	for app, c := range apps {
		if days[day][app] == nil {
			days[day][app] = Counts{}
		}
		for k, v := range c {
			if v > 0 && v < 1e12 {
				days[day][app][k] += v
			}
		}
	}
	b, err := json.Marshal(days)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(s.Dir, m+".json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.Dir, m+".json"))
}

// Days returns the month's counts: day -> app -> counts (a copy).
func (s *Store) Days(month string) (map[string]map[string]Counts, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	days, err := s.month(month)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]Counts{}
	for d, apps := range days {
		out[d] = map[string]Counts{}
		for a, c := range apps {
			cc := Counts{}
			for k, v := range c {
				cc[k] = v
			}
			out[d][a] = cc
		}
	}
	return out, nil
}

// Tier is a Cloudflare plan's allowances: Daily or Monthly per metric (a
// metric with neither has no allowance there). Price is the monthly price
// and Over the price per million beyond Monthly (the Workers Paid plan).
type Tier struct {
	Name    string             `json:"name"`
	Plan    string             `json:"plan"`
	Price   float64            `json:"price_usd"`
	Daily   map[string]float64 `json:"daily,omitempty"`
	Monthly map[string]float64 `json:"monthly,omitempty"`
	Over    map[string]float64 `json:"overage_usd_per_million,omitempty"`
	// Unlimited means beyond the allowances it's billed, never stopped.
	Unlimited bool   `json:"unlimited"`
	Note      string `json:"note,omitempty"`
}

// TiersAsOf is when Tiers was checked against Cloudflare's pricing pages.
const TiersAsOf = "2025-06"

// Tiers: min is Workers Free, mid the Workers Paid plan's included usage,
// max the Paid plan with usage beyond it billed.
var Tiers = []Tier{
	{
		Name: "min", Plan: "Workers Free",
		Daily: map[string]float64{
			"requests": 100_000, "d1_rows_read": 5_000_000, "d1_rows_written": 100_000,
			"kv_reads": 100_000, "kv_writes": 1_000, "kv_deletes": 1_000, "kv_lists": 1_000,
		},
		Monthly: map[string]float64{"r2_class_a": 1_000_000, "r2_class_b": 10_000_000},
		Note:    "Over a daily limit, requests fail until 00:00 UTC.",
	},
	{
		Name: "mid", Plan: "Workers Paid (included usage)", Price: 5,
		Monthly: map[string]float64{
			"requests": 10_000_000, "d1_rows_read": 25_000_000_000, "d1_rows_written": 50_000_000,
			"kv_reads": 10_000_000, "kv_writes": 1_000_000, "kv_deletes": 1_000_000, "kv_lists": 1_000_000,
			"r2_class_a": 1_000_000, "r2_class_b": 10_000_000,
		},
		Note: "Usage beyond the included amounts is billed (see max).",
	},
	{
		Name: "max", Plan: "Workers Paid (billed beyond included)", Price: 5, Unlimited: true,
		Monthly: map[string]float64{
			"requests": 10_000_000, "d1_rows_read": 25_000_000_000, "d1_rows_written": 50_000_000,
			"kv_reads": 10_000_000, "kv_writes": 1_000_000, "kv_deletes": 1_000_000, "kv_lists": 1_000_000,
			"r2_class_a": 1_000_000, "r2_class_b": 10_000_000,
		},
		Over: map[string]float64{
			"requests": 0.30, "d1_rows_read": 0.001, "d1_rows_written": 1.00,
			"kv_reads": 0.50, "kv_writes": 5.00, "kv_deletes": 5.00, "kv_lists": 5.00,
			"r2_class_a": 4.50, "r2_class_b": 0.36,
		},
		Note: "No usage ceiling; the estimate is the month's projected bill. CPU time isn't metered on stock workerd.",
	},
}

// Metric is one metric of a group's usage.
type Metric struct {
	Today     float64 `json:"today"`
	Month     float64 `json:"month"`     // month to date
	Projected float64 `json:"projected"` // the month at this rate
	MaxDay    float64 `json:"max_day"`   // the busiest day this month
	Top       []Share `json:"top,omitempty"`
}

// Share is one app's part of a metric this month.
type Share struct {
	App   string  `json:"app"`
	Value float64 `json:"value"`
}

// Verdict is how a group's usage fits a tier.
type Verdict struct {
	Tier string `json:"tier"`
	// Fits: no allowance exceeded on any day so far nor in the projected
	// month (for an unlimited tier: always).
	Fits bool `json:"fits"`
	// Worst is the metric closest to (or furthest over) its allowance and
	// its use of it in percent (the busiest day for a daily allowance, the
	// projected month for a monthly one).
	Worst   string  `json:"worst,omitempty"`
	Percent float64 `json:"percent"`
	// Over lists the allowances exceeded.
	Over []string `json:"over,omitempty"`
	// CostUSD is the projected month's price (tiers with a price).
	CostUSD float64 `json:"cost_usd,omitempty"`
}

// Group is a pool (a Cloudflare account) and its apps' usage.
type Group struct {
	Pool     string            `json:"pool"`
	Apps     []string          `json:"apps"`
	Metrics  map[string]Metric `json:"metrics"`
	Verdicts []Verdict         `json:"verdicts"`
}

// Report is usage for the month so far.
type Report struct {
	Month       string  `json:"month"`
	Today       string  `json:"today"`
	DaysElapsed float64 `json:"days_elapsed"`
	DaysInMonth int     `json:"days_in_month"`
	TiersAsOf   string  `json:"tiers_as_of"`
	Tiers       []Tier  `json:"tiers"`
	Groups      []Group `json:"groups"`
	Metered     string  `json:"metered"`
}

// Build reports the month's usage of groups (pool -> apps); days is the
// month's counts (day -> app -> counts) and now the time of the report.
func Build(groups map[string][]string, days map[string]map[string]Counts, now time.Time) Report {
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	inMonth := start.AddDate(0, 1, 0).Sub(start).Hours() / 24
	elapsed := now.Sub(start).Hours() / 24
	if elapsed < 1 {
		elapsed = 1 // the first day projects as a whole day
	}
	today := now.Format("2006-01-02")
	r := Report{
		Month: now.Format("2006-01"), Today: today, DaysElapsed: round(elapsed, 2), DaysInMonth: int(inMonth),
		TiersAsOf: TiersAsOf, Tiers: Tiers,
		Metered: "Requests of every Worker; D1 rows and queries, KV and R2 operations of every Worker (a celld Worker's from its first deploy that counts them). Not metered: CPU time, Durable Objects.",
	}
	pools := make([]string, 0, len(groups))
	for p := range groups {
		pools = append(pools, p)
	}
	sort.Strings(pools)
	for _, pool := range pools {
		apps := append([]string(nil), groups[pool]...)
		sort.Strings(apps)
		if apps == nil {
			apps = []string{} // an empty pool
		}
		g := Group{Pool: pool, Apps: apps, Metrics: map[string]Metric{}}
		for _, m := range Metrics {
			var met Metric
			perApp := map[string]float64{}
			for day, byApp := range days {
				var v float64
				for _, a := range apps {
					v += byApp[a][m]
					perApp[a] += byApp[a][m]
				}
				met.Month += v
				if day == today {
					met.Today = v
				}
				met.MaxDay = max(met.MaxDay, v)
			}
			met.Projected = round(met.Month/elapsed*inMonth, 0)
			for a, v := range perApp {
				if v > 0 {
					met.Top = append(met.Top, Share{a, v})
				}
			}
			sort.Slice(met.Top, func(i, j int) bool { return met.Top[i].Value > met.Top[j].Value })
			if len(met.Top) > 5 {
				met.Top = met.Top[:5]
			}
			g.Metrics[m] = met
		}
		for _, t := range Tiers {
			g.Verdicts = append(g.Verdicts, verdict(t, g.Metrics))
		}
		r.Groups = append(r.Groups, g)
	}
	return r
}

func verdict(t Tier, ms map[string]Metric) Verdict {
	v := Verdict{Tier: t.Name, Fits: true, CostUSD: t.Price}
	consider := func(metric string, used, allowed float64, per string) {
		if allowed <= 0 {
			return
		}
		pct := used / allowed * 100
		if pct >= v.Percent {
			v.Worst, v.Percent = metric, round(pct, 1)
		}
		if used > allowed {
			v.Over = append(v.Over, fmt.Sprintf("%s (%s)", metric, per))
			if !t.Unlimited {
				v.Fits = false
			}
			if price, ok := t.Over[metric]; ok && per == "month" {
				v.CostUSD += (used - allowed) / 1e6 * price
			}
		}
	}
	for _, m := range Metrics {
		consider(m, ms[m].MaxDay, t.Daily[m], "day")
		consider(m, ms[m].Projected, t.Monthly[m], "month")
	}
	v.CostUSD = round(v.CostUSD, 2)
	sort.Strings(v.Over)
	return v
}

func round(v float64, places int) float64 {
	p := 1.0
	for range places {
		p *= 10
	}
	if v >= 0 {
		return float64(int64(v*p+0.5)) / p
	}
	return float64(int64(v*p-0.5)) / p
}

// Month is "2006-01" for t.
func Month(t time.Time) string { return t.UTC().Format("2006-01") }

// ValidMonth reports whether m looks like "2006-01".
var monthRe = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}$`)

func ValidMonth(m string) bool {
	if !monthRe.MatchString(m) {
		return false
	}
	_, err := time.Parse("2006-01", m)
	return err == nil
}

// Ingest serves POST <prefix>/{pool}: a pool's meter sink posting
// {app: counts}, with the pool's token. Apps outside the pool are dropped.
type Ingest struct {
	Store *Store
	Token func(pool string) string
	// Apps reports whether app runs in pool.
	InPool func(pool, app string) bool
}

func (in Ingest) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	pool := r.PathValue("pool")
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if pool == "" || subtle.ConstantTimeCompare([]byte(token), []byte(in.Token(pool))) != 1 {
		http.Error(w, "bad token for pool "+pool, http.StatusUnauthorized)
		return
	}
	var body map[string]Counts
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	for app := range body {
		if in.InPool != nil && !in.InPool(pool, app) {
			delete(body, app)
		}
	}
	if err := in.Store.Add(body); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
