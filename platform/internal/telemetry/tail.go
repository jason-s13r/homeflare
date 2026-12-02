package telemetry

import (
	"encoding/json"
	"net/http"
	"time"
)

// ServeTail streams a tail session's events over a WebSocket in Cloudflare's
// trace-v1 format, which `wrangler tail` reads.
func (s *Service) ServeTail(w http.ResponseWriter, r *http.Request, id string) {
	t, ok := s.Tail(id)
	if !ok {
		http.Error(w, "no such tail (it may have expired)", http.StatusNotFound)
		return
	}
	ws, err := upgrade(w, r, "trace-v1")
	if err != nil {
		return
	}
	events, cancel := s.Subscribe(t.App, t.Filter)
	defer cancel()
	gone := make(chan struct{})
	go func() {
		_ = ws.readLoop()
		close(gone)
	}()
	check := time.NewTicker(5 * time.Second)
	defer check.Stop()
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				ws.Close(1001, "tail closed")
				return
			}
			b, _ := json.Marshal(CloudflareTraceItem(ev))
			if ws.WriteText(b) != nil {
				ws.Close(1011, "write failed")
				return
			}
		case <-check.C:
			if _, ok := s.Tail(id); !ok {
				ws.Close(1000, "tail deleted or expired")
				return
			}
		case <-gone:
			ws.c.Close()
			return
		case <-r.Context().Done():
			ws.Close(1001, "server shutting down")
			return
		}
	}
}

// CloudflareTraceItem renders ev as a Cloudflare tail message.
func CloudflareTraceItem(ev Event) map[string]any {
	logs := make([]map[string]any, 0, len(ev.Logs))
	for _, l := range ev.Logs {
		logs = append(logs, map[string]any{"message": []string{l.Message}, "level": l.Level, "timestamp": l.Timestamp})
	}
	exceptions := make([]map[string]any, 0, len(ev.Exceptions))
	for _, e := range ev.Exceptions {
		x := map[string]any{"name": e.Name, "message": e.Message, "timestamp": e.Timestamp}
		if e.Stack != "" {
			x["stack"] = e.Stack
		}
		exceptions = append(exceptions, x)
	}
	var event map[string]any
	switch ev.Type {
	case "fetch":
		req := map[string]any{"url": "", "method": "GET", "headers": map[string]string{}, "cf": map[string]any{}}
		if ev.Request != nil {
			req["url"], req["method"] = ev.Request.URL, ev.Request.Method
			if ev.Request.Headers != nil {
				req["headers"] = ev.Request.Headers
			}
		}
		event = map[string]any{"request": req}
		if ev.Response != nil {
			event["response"] = map[string]any{"status": ev.Response.Status}
		}
	case "scheduled":
		event = map[string]any{"cron": ev.Cron, "scheduledTime": ev.Timestamp}
	case "alarm":
		event = map[string]any{"scheduledTime": ev.Timestamp}
	default:
		event = map[string]any{"type": ev.Type}
	}
	outcome := ev.Outcome
	if outcome == "" {
		outcome = "ok"
	}
	return map[string]any{
		"scriptName":               ev.App,
		"outcome":                  outcome,
		"eventTimestamp":           ev.Timestamp,
		"event":                    event,
		"logs":                     logs,
		"exceptions":               exceptions,
		"diagnosticsChannelEvents": []any{},
		"truncated":                false,
	}
}
