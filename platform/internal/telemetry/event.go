package telemetry

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Event is one Worker invocation: a request, a cron run or a Durable Object
// alarm, with the console output and exceptions it produced. It's what the
// Logs tab lists and `wrangler tail` streams.
type Event struct {
	ID         string      `json:"id"`
	App        string      `json:"app"`
	TraceID    string      `json:"trace_id,omitempty"`
	Timestamp  int64       `json:"timestamp"` // unix milliseconds
	Type       string      `json:"type"`      // fetch | scheduled | alarm | startup | <celld span name>
	Outcome    string      `json:"outcome"`   // ok | exception | unknown
	Request    *Request    `json:"request,omitempty"`
	Response   *Response   `json:"response,omitempty"`
	DurationMs float64     `json:"duration_ms"`
	Cron       string      `json:"cron,omitempty"`
	Cell       string      `json:"cell,omitempty"` // Durable Object class and id
	Logs       []Log       `json:"logs"`
	Exceptions []Exception `json:"exceptions"`
}

type Request struct {
	Method   string            `json:"method"`
	URL      string            `json:"url"`
	Headers  map[string]string `json:"headers,omitempty"`
	ClientIP string            `json:"client_ip,omitempty"`
}

type Response struct {
	Status int `json:"status"`
}

type Log struct {
	Timestamp int64  `json:"timestamp"`
	Level     string `json:"level"` // debug | log | warn | error
	Message   string `json:"message"`
}

type Exception struct {
	Timestamp int64  `json:"timestamp"`
	Name      string `json:"name"`
	Message   string `json:"message"`
	Stack     string `json:"stack,omitempty"`
}

// access is one line of Caddy's JSON access log.
type access struct {
	TS      float64 `json:"ts"`
	TraceID string  `json:"traceID"`
	Request struct {
		ClientIP string              `json:"client_ip"`
		Proto    string              `json:"proto"`
		Method   string              `json:"method"`
		Host     string              `json:"host"`
		URI      string              `json:"uri"`
		TLS      *json.RawMessage    `json:"tls"`
		Headers  map[string][]string `json:"headers"`
	} `json:"request"`
	Duration float64 `json:"duration"` // seconds
	Status   int     `json:"status"`
}

// pending collects the pieces of one trace until it's complete.
type pending struct {
	first, last int64 // unix milliseconds, when pieces arrived
	access      *access
	spans       []Span
	logs        []LogRecord
}

func levelOf(severity int) string {
	switch {
	case severity == 0:
		return "log"
	case severity <= 8:
		return "debug"
	case severity <= 12:
		return "log"
	case severity <= 16:
		return "warn"
	default:
		return "error"
	}
}

// entry reports whether s starts an invocation: celld started it, or it
// continues a trace from outside celld (Caddy's span).
func entry(s Span) bool {
	return s.ParentSpanID == "" || s.Attrs["celld.parent_remote"] == "true"
}

// complete reports whether p has what it needs to become an event.
func (p *pending) complete() bool {
	for _, s := range p.spans {
		if entry(s) && s.Name != "celld.cell_startup" {
			return true
		}
	}
	return false
}

// build turns a trace's pieces into an event. app is the fallback when no
// celld piece names it (Caddy saw a request the runtime never answered).
func (p *pending) build(app string) (Event, bool) {
	ev := Event{Logs: []Log{}, Exceptions: []Exception{}, Outcome: "ok"}
	var root *Span
	for i := range p.spans {
		s := &p.spans[i]
		if s.Service != "" {
			ev.App = s.Service
		}
		if entry(*s) && (root == nil || root.Name == "celld.cell_startup") {
			root = s
		}
		if s.StatusCode == 2 {
			ev.Outcome = "exception"
			ex := parseException(s.StatusMessage, int64(s.End/1e6))
			if !slices.ContainsFunc(ev.Exceptions, func(e Exception) bool { return e.Message == ex.Message && e.Name == ex.Name }) {
				ev.Exceptions = append(ev.Exceptions, ex)
			}
		}
	}
	for _, l := range p.logs {
		if ev.App == "" {
			ev.App = l.Service
		}
		ev.Logs = append(ev.Logs, Log{Timestamp: int64(l.Time / 1e6), Level: levelOf(l.SeverityNumber), Message: l.Body})
		if ev.TraceID == "" {
			ev.TraceID = l.TraceID
		}
	}
	slices.SortStableFunc(ev.Logs, func(a, b Log) int { return int(a.Timestamp - b.Timestamp) })
	if ev.App == "" {
		ev.App = app
	}
	if ev.App == "" {
		return ev, false
	}

	if root != nil {
		ev.TraceID = root.TraceID
		ev.Timestamp = int64(root.Start / 1e6)
		ev.DurationMs = float64(root.End-root.Start) / 1e6
		cell := root.Attrs["celld.cell"]
		switch {
		case root.Name == "celld.alarm" && strings.HasPrefix(cell, ".cron:"):
			ev.Type = "scheduled"
		case root.Name == "celld.alarm":
			ev.Type, ev.Cell = "alarm", cell
		case root.Name == "celld.cell_startup":
			ev.Type, ev.Cell = "startup", cell
		case root.Name == "celld.fetch" || root.Name == "celld.cell_fetch":
			ev.Type, ev.Cell = "fetch", cell
		default:
			ev.Type, ev.Cell = strings.TrimPrefix(root.Name, "celld."), cell
		}
	}
	if a := p.access; a != nil {
		ev.Type = "fetch"
		if ev.TraceID == "" {
			ev.TraceID = a.TraceID
		}
		start := int64(a.TS*1000) - int64(a.Duration*1000)
		ev.Timestamp = start
		ev.DurationMs = a.Duration * 1000
		ev.Request = &Request{Method: a.Request.Method, URL: requestURL(a), Headers: flatHeaders(a.Request.Headers), ClientIP: clientIP(a)}
		ev.Response = &Response{Status: a.Status}
		if root == nil && a.Status >= 500 {
			ev.Outcome = "unknown" // the runtime didn't answer (not running, crashed)
		}
	}
	if ev.Type == "" {
		ev.Type = "log"
	}
	if ev.Timestamp == 0 && len(ev.Logs) > 0 {
		ev.Timestamp = ev.Logs[0].Timestamp
	}
	if ev.Timestamp == 0 {
		ev.Timestamp = p.first
	}
	ev.DurationMs = math.Round(ev.DurationMs*1000) / 1000
	ev.ID = ev.TraceID
	if ev.ID == "" {
		ev.ID = strconv.FormatUint(rand.Uint64(), 16)
	}
	return ev, true
}

func requestURL(a *access) string {
	scheme := "http"
	if a.Request.TLS != nil {
		scheme = "https"
	}
	// cloudflared talks plain HTTP to Caddy; the visitor used HTTPS.
	if v := first(a.Request.Headers, "X-Forwarded-Proto"); v != "" {
		scheme = v
	}
	return scheme + "://" + a.Request.Host + a.Request.URI
}

// clientIP is the visitor's address as Caddy determined it: it reads
// Cf-Connecting-Ip only from cloudflared (its trusted proxy), so a client
// can't set its own.
func clientIP(a *access) string {
	return a.Request.ClientIP
}

func first(h map[string][]string, key string) string {
	for k, v := range h {
		if strings.EqualFold(k, key) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// flatHeaders keeps one value per header, lower-cased like Cloudflare's tail.
// Caddy already redacts Cookie and Authorization.
// ServicePrefix marks a Service's events: they're stored as "@<hostname>",
// next to the Workers' own.
const ServicePrefix = "@"

// secretHeader matches headers that carry credentials. Caddy redacts
// Cookie and Authorization itself; self-hosted apps use others
// (X-Emby-Token, X-Api-Key, X-Auth-Token…).
var secretHeader = regexp.MustCompile(`(?i)(auth|token|key|secret|session|cookie|password|credential|signature)`)

func flatHeaders(h map[string][]string) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		k = strings.ToLower(k)
		if secretHeader.MatchString(k) && k != "sec-websocket-key" {
			out[k] = "REDACTED"
			continue
		}
		out[k] = strings.Join(v, ", ")
	}
	return out
}

// parseException reads celld's span status, e.g.
// "rejected: Error: kaboom [at fetch (worker.js:32:39)]".
func parseException(msg string, ts int64) Exception {
	ex := Exception{Timestamp: ts, Name: "Error"}
	msg = strings.TrimSpace(msg)
	for _, p := range []string{"rejected: ", "threw: ", "exception: "} {
		msg = strings.TrimPrefix(msg, p)
	}
	if i := strings.LastIndex(msg, " [at "); i >= 0 && strings.HasSuffix(msg, "]") {
		ex.Stack = "    at " + strings.TrimSuffix(msg[i+5:], "]")
		msg = msg[:i]
	}
	if i := strings.Index(msg, ": "); i > 0 && !strings.ContainsAny(msg[:i], " \t") {
		ex.Name, msg = msg[:i], msg[i+2:]
	}
	ex.Message = msg
	return ex
}
