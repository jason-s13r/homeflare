package telemetry

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Workers in a workerd pool report through the pool's tail Worker, which
// posts each app's trace events (Cloudflare's TraceItem, as JSON) here:
// POST /otlp/tail/{app}, with the app's token. Each becomes an entry span
// and log records in the trace Caddy's traceparent names, so the request
// Caddy logged and the Worker's logs make one event, as celld's spans do.

// traceItem is the part of a TraceItem Homeflare uses.
type traceItem struct {
	EventTimestamp  float64         `json:"eventTimestamp"`
	Outcome         string          `json:"outcome"`
	WallTime        float64         `json:"wallTime"`
	CPUTime         float64         `json:"cpuTime"`
	Entrypoint      string          `json:"entrypoint"`
	DurableObjectID string          `json:"durableObjectId"`
	Event           json.RawMessage `json:"event"`
	Logs            []struct {
		Timestamp float64 `json:"timestamp"`
		Level     string  `json:"level"`
		Message   any     `json:"message"`
	} `json:"logs"`
	Exceptions []struct {
		Timestamp float64 `json:"timestamp"`
		Name      string  `json:"name"`
		Message   string  `json:"message"`
		Stack     string  `json:"stack"`
	} `json:"exceptions"`
}

var severities = map[string]int{"debug": 5, "info": 9, "log": 9, "warn": 13, "error": 17}

// HandleTail serves POST /otlp/tail/{app}.
func (s *Service) HandleTail(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if app == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.Token(app))) != 1 {
		http.Error(w, "bad token for "+app, http.StatusUnauthorized)
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var items []traceItem
	if err := json.Unmarshal(b, &items); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var spans []Span
	var logs []LogRecord
	for _, it := range items {
		sp, ls := tailPieces(app, it)
		spans = append(spans, sp)
		logs = append(logs, ls...)
	}
	s.addSpans(spans)
	s.addLogs(logs)
	w.WriteHeader(http.StatusNoContent)
}

// tailPieces turns one trace item into an entry span and its logs.
func tailPieces(app string, it traceItem) (Span, []LogRecord) {
	var ev struct {
		Request *struct {
			URL     string            `json:"url"`
			Method  string            `json:"method"`
			Headers map[string]string `json:"headers"`
		} `json:"request"`
		Response *struct {
			Status int `json:"status"`
		} `json:"response"`
		Cron          string `json:"cron"`
		ScheduledTime any    `json:"scheduledTime"`
	}
	_ = json.Unmarshal(it.Event, &ev)
	trace, parent := "", ""
	if ev.Request != nil {
		trace, parent = traceparent(ev.Request.Headers["traceparent"])
	}
	if trace == "" {
		trace = randomHex(16)
	}
	start := uint64(it.EventTimestamp * 1e6)
	name := "fetch"
	switch {
	case ev.Request != nil:
	case ev.Cron != "":
		name = "scheduled"
	case it.DurableObjectID != "":
		name = "alarm"
	default:
		name = "event"
	}
	sp := Span{
		TraceID: trace, SpanID: randomHex(8), Name: name, Kind: 2,
		Start: start, End: start + uint64(it.WallTime*1e6),
		Attrs: map[string]string{}, Service: app, StatusCode: 1,
	}
	// The entry span of this trace, under Caddy's request when it has one.
	sp.Attrs["celld.parent_remote"] = "true"
	sp.ParentSpanID = parent
	if it.DurableObjectID != "" {
		// Class:id, as celld names a cell.
		sp.Attrs["celld.cell"] = it.DurableObjectID
		if it.Entrypoint != "" {
			sp.Attrs["celld.cell"] = it.Entrypoint + ":" + it.DurableObjectID
		}
	}
	if it.Entrypoint != "" {
		sp.Attrs["entrypoint"] = it.Entrypoint
	}
	if ev.Response != nil {
		sp.Attrs["http.response.status_code"] = fmt.Sprint(ev.Response.Status)
	}
	if it.Outcome != "" && it.Outcome != "ok" {
		sp.StatusCode = 2
		sp.StatusMessage = it.Outcome
		for _, ex := range it.Exceptions {
			sp.StatusMessage = ex.Name + ": " + ex.Message
		}
	}
	var logs []LogRecord
	for _, l := range it.Logs {
		logs = append(logs, LogRecord{
			Time: uint64(l.Timestamp * 1e6), SeverityNumber: severities[l.Level],
			Body: logMessage(l.Message), TraceID: trace, SpanID: sp.SpanID, Service: app,
		})
	}
	return sp, logs
}

// logMessage is console.log's arguments as one line.
func logMessage(m any) string {
	parts, ok := m.([]any)
	if !ok {
		parts = []any{m}
	}
	var out []string
	for _, p := range parts {
		if s, ok := p.(string); ok {
			out = append(out, s)
			continue
		}
		b, _ := json.Marshal(p)
		out = append(out, string(b))
	}
	return strings.Join(out, " ")
}

// traceparent reads a W3C traceparent: 00-<trace>-<span>-<flags>.
func traceparent(h string) (trace, span string) {
	parts := strings.Split(strings.TrimSpace(h), "-")
	if len(parts) != 4 || len(parts[1]) != 32 || len(parts[2]) != 16 {
		return "", ""
	}
	return parts[1], parts[2]
}
