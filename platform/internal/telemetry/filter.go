package telemetry

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
)

// Filter selects events. The zero Filter matches everything. It covers
// Cloudflare's tail filters (wrangler tail --status, --method, --header,
// --ip, --search, --sampling-rate) and the Logs tab's controls.
type Filter struct {
	Outcomes     []string `json:"outcome,omitempty"`   // ok | exception | unknown
	Methods      []string `json:"method,omitempty"`    // GET, POST, ...
	ClientIPs    []string `json:"client_ip,omitempty"` // "self" isn't supported
	HeaderKey    string   `json:"header_key,omitempty"`
	HeaderQuery  string   `json:"header_query,omitempty"`
	Query        string   `json:"query,omitempty"` // text in logs, exceptions or the URL
	SamplingRate float64  `json:"sampling_rate,omitempty"`
	Levels       []string `json:"level,omitempty"` // only events with a log line at one of these levels
	Types        []string `json:"type,omitempty"`
	Issue        string   `json:"issue,omitempty"` // only events showing this issue (an Issue's ID)
	Since        int64    `json:"since,omitempty"` // unix ms: only events from then on
	// Statuses are response statuses: exact ("404") or a class ("4xx").
	Statuses []string `json:"status,omitempty"`
	MinMs    float64  `json:"min_ms,omitempty"` // only events that took at least this long
	// Where are field=value conditions on GroupFields, all of which must hold.
	Where []Where `json:"where,omitempty"`
}

// Where is one condition: the event's field (see GroupFields) has Value.
type Where struct {
	Field string `json:"field"`
	Value string `json:"value"`
	Not   bool   `json:"not,omitempty"`
}

// cfFilter is one entry of Cloudflare's {"filters": [...]} tail body.
type cfFilter struct {
	SamplingRate float64         `json:"sampling_rate"`
	Outcome      []string        `json:"outcome"`
	Method       json.RawMessage `json:"method"`
	ClientIP     json.RawMessage `json:"client_ip"`
	Query        string          `json:"query"`
	Header       *struct {
		Key   string `json:"key"`
		Query string `json:"query"`
	} `json:"header"`
}

// ParseCloudflareFilters reads the body of POST .../workers/scripts/{name}/tails.
func ParseCloudflareFilters(body []byte) (Filter, error) {
	var f Filter
	if len(strings.TrimSpace(string(body))) == 0 {
		return f, nil
	}
	var req struct {
		Filters []cfFilter `json:"filters"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return f, err
	}
	for _, c := range req.Filters {
		if c.SamplingRate > 0 {
			f.SamplingRate = c.SamplingRate
		}
		for _, o := range c.Outcome {
			// Cloudflare's error outcomes all mean "it failed" here.
			switch o {
			case "exceededCpu", "exceededMemory", "exceededWallTime", "scriptNotFound":
				o = "exception"
			}
			if !slices.Contains(f.Outcomes, o) {
				f.Outcomes = append(f.Outcomes, o)
			}
		}
		f.Methods = append(f.Methods, stringOrList(c.Method)...)
		f.ClientIPs = append(f.ClientIPs, stringOrList(c.ClientIP)...)
		if c.Query != "" {
			f.Query = c.Query
		}
		if c.Header != nil {
			f.HeaderKey, f.HeaderQuery = c.Header.Key, c.Header.Query
		}
	}
	return f, nil
}

func stringOrList(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var one string
	if json.Unmarshal(raw, &one) == nil && one != "" {
		return []string{one}
	}
	return nil
}

// Match reports whether ev passes the filter. Sampling is random, so live
// streams apply it and history queries don't.
func (f Filter) Match(ev Event) bool {
	if len(f.Outcomes) > 0 && !slices.Contains(f.Outcomes, ev.Outcome) {
		return false
	}
	if len(f.Types) > 0 && !slices.Contains(f.Types, ev.Type) {
		return false
	}
	if len(f.Methods) > 0 && (ev.Request == nil || !slices.ContainsFunc(f.Methods, func(m string) bool {
		return strings.EqualFold(m, ev.Request.Method)
	})) {
		return false
	}
	if len(f.ClientIPs) > 0 && (ev.Request == nil || !slices.Contains(f.ClientIPs, ev.Request.ClientIP)) {
		return false
	}
	if f.HeaderKey != "" {
		if ev.Request == nil {
			return false
		}
		v, ok := ev.Request.Headers[strings.ToLower(f.HeaderKey)]
		if !ok || (f.HeaderQuery != "" && !strings.Contains(v, f.HeaderQuery)) {
			return false
		}
	}
	if len(f.Levels) > 0 && !slices.ContainsFunc(ev.Logs, func(l Log) bool { return slices.Contains(f.Levels, l.Level) }) &&
		!(slices.Contains(f.Levels, "error") && len(ev.Exceptions) > 0) {
		return false
	}
	if f.Issue != "" && !slices.Contains(IssueIDs(ev), f.Issue) {
		return false
	}
	if f.Since > 0 && ev.Timestamp < f.Since {
		return false
	}
	if len(f.Statuses) > 0 && !slices.ContainsFunc(f.Statuses, func(s string) bool { return matchStatus(ev, s) }) {
		return false
	}
	if f.MinMs > 0 && ev.DurationMs < f.MinMs {
		return false
	}
	for _, w := range f.Where {
		if slices.Contains(groupKeys(ev, w.Field), w.Value) == w.Not {
			return false
		}
	}
	if f.Query != "" && !matchText(ev, strings.ToLower(f.Query)) {
		return false
	}
	return true
}

func (f Filter) sample() bool {
	return f.SamplingRate <= 0 || f.SamplingRate >= 1 || rand.Float64() < f.SamplingRate
}

func matchText(ev Event, q string) bool {
	has := func(s string) bool { return strings.Contains(strings.ToLower(s), q) }
	if ev.Request != nil && has(ev.Request.URL) {
		return true
	}
	for _, l := range ev.Logs {
		if has(l.Message) {
			return true
		}
	}
	for _, e := range ev.Exceptions {
		if has(e.Name) || has(e.Message) {
			return true
		}
	}
	return has(ev.TraceID) || has(ev.Cell)
}

// matchStatus: the event's response status is s ("404") or in its class
// ("4xx").
func matchStatus(ev Event, s string) bool {
	if ev.Response == nil || ev.Response.Status == 0 {
		return false
	}
	code := strconv.Itoa(ev.Response.Status)
	if len(s) == 3 && strings.HasSuffix(strings.ToLower(s), "xx") {
		return code[0] == s[0]
	}
	return code == s
}
