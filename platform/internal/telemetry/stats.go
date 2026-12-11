package telemetry

import (
	"sort"
	"strconv"
	"strings"
)

// Stats is a histogram of the events matching a filter, and their counts by
// one field: the Logs tab's chart and its "group by" table.
type Stats struct {
	Since    int64       `json:"since"`
	Until    int64       `json:"until"`
	BucketMs int64       `json:"bucket_ms"`
	Buckets  []StatCount `json:"buckets"`
	Total    StatCount   `json:"total"`
	GroupBy  string      `json:"group_by,omitempty"`
	Groups   []Group     `json:"groups,omitempty"`
}

// StatCount counts events: all of them, and the failed ones.
type StatCount struct {
	T      int64 `json:"t,omitempty"`
	Events int   `json:"events"`
	Errors int   `json:"errors"`
}

// Group is one value of the grouped field.
type Group struct {
	Key    string  `json:"key"`
	Events int     `json:"events"`
	Errors int     `json:"errors"`
	P50Ms  float64 `json:"p50_ms"`
	P90Ms  float64 `json:"p90_ms"`
	P95Ms  float64 `json:"p95_ms"`
	P99Ms  float64 `json:"p99_ms"`
	durs   []float64
}

// GroupFields are the fields events can be grouped by.
var GroupFields = []string{"app", "path", "status", "method", "type", "outcome", "level", "cell", "host", "client_ip", "user_agent", "exception"}

const statBuckets = 60

// groupKeys is the values of field for an event: one, except for level
// and exception, which an event can have several of.
func groupKeys(ev Event, field string) []string {
	req := ev.Request
	switch field {
	case "app":
		return []string{ev.App}
	case "path":
		if req != nil {
			return []string{requestPath(req.URL)}
		}
	case "host":
		if req != nil {
			if h := hostOf(req.URL); h != "" {
				return []string{h}
			}
		}
	case "status":
		if ev.Response != nil {
			return []string{strconv.Itoa(ev.Response.Status)}
		}
	case "method":
		if req != nil {
			return []string{req.Method}
		}
	case "type":
		return []string{ev.Type}
	case "outcome":
		return []string{ev.Outcome}
	case "cell":
		if ev.Cell != "" {
			class, _, _ := strings.Cut(ev.Cell, ":")
			return []string{class}
		}
	case "client_ip":
		if req != nil && req.ClientIP != "" {
			return []string{req.ClientIP}
		}
	case "user_agent":
		if req != nil && req.Headers["user-agent"] != "" {
			return []string{req.Headers["user-agent"]}
		}
	case "level":
		var out []string
		for _, l := range ev.Logs {
			if !contains(out, l.Level) {
				out = append(out, l.Level)
			}
		}
		return out
	case "exception":
		var out []string
		for _, x := range ev.Exceptions {
			if k := strings.TrimSpace(x.Name + ": " + normalize(x.Message)); !contains(out, k) {
				out = append(out, k)
			}
		}
		return out
	}
	return nil
}

func hostOf(raw string) string {
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	return s
}

// Stats counts apps' events matching f from since to until, by time and by
// the field group (none if empty).
func (s *Service) Stats(apps []string, f Filter, since, until int64, group string) (Stats, error) {
	if until <= since {
		until = since + 1
	}
	step := max(1, (until-since+statBuckets-1)/statBuckets)
	st := Stats{Since: since, Until: until, BucketMs: step, Buckets: make([]StatCount, statBuckets), GroupBy: group}
	for i := range st.Buckets {
		st.Buckets[i].T = since + int64(i)*step
	}
	groups := map[string]*Group{}
	f.SamplingRate = 0
	for _, app := range apps {
		err := s.scan(app, since, until, func(ev Event) {
			if !f.Match(ev) {
				return
			}
			failed := ev.Outcome == "exception" || (ev.Response != nil && ev.Response.Status >= 500)
			st.Total.Events++
			if i := int((ev.Timestamp - since) / step); i >= 0 && i < statBuckets {
				st.Buckets[i].Events++
				if failed {
					st.Buckets[i].Errors++
				}
			}
			if failed {
				st.Total.Errors++
			}
			if group == "" {
				return
			}
			for _, k := range groupKeys(ev, group) {
				g := groups[k]
				if g == nil {
					if len(groups) >= maxDistinct {
						k = "(other)"
						if g = groups[k]; g == nil {
							g = &Group{Key: k}
							groups[k] = g
						}
					} else {
						g = &Group{Key: k}
						groups[k] = g
					}
				}
				g.Events++
				if failed {
					g.Errors++
				}
				g.durs = append(g.durs, ev.DurationMs)
			}
		})
		if err != nil {
			return st, err
		}
	}
	if group != "" {
		st.Groups = make([]Group, 0, len(groups))
		for _, g := range groups {
			g.P50Ms, g.P90Ms, g.P95Ms, g.P99Ms = quantiles(g.durs)
			g.durs = nil
			st.Groups = append(st.Groups, *g)
		}
		sort.Slice(st.Groups, func(i, j int) bool {
			if st.Groups[i].Events != st.Groups[j].Events {
				return st.Groups[i].Events > st.Groups[j].Events
			}
			return st.Groups[i].Key < st.Groups[j].Key
		})
		st.Groups = st.Groups[:min(len(st.Groups), 50)]
	}
	return st, nil
}
