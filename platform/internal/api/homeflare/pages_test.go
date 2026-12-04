package homeflare

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestQueuePages covers the Dashboard's queue endpoints: the queue with its
// producers, consumer and dead-letter sources, celld's info, peek and actions.
func TestQueuePages(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	acct := "/client/v4/accounts/" + e.accountID(tok)
	for _, name := range []string{"jobs", "jobs-dlq"} {
		if r := e.json("POST", acct+"/queues", tok, map[string]string{"queue_name": name}); !r.Success {
			t.Fatalf("create %s: %+v", name, r.Errors)
		}
	}
	meta := map[string]any{
		"main_module": "index.js", "compatibility_date": "2026-11-01",
		"bindings": []map[string]any{{"name": "QUEUE", "type": "queue", "queue_name": "jobs"}},
	}
	body, ct := scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/worker-a", tok, body, ct); !r.Success {
		t.Fatalf("upload: %+v", r.Errors)
	}
	var list []queueView
	r := e.do("GET", "/homeflare/v1/queues", tok, nil, "")
	if err := json.Unmarshal(r.Result, &list); err != nil || len(list) != 2 {
		t.Fatalf("list: %s", r.Result)
	}
	consumer := map[string]any{
		"type": "worker", "script_name": "worker-a",
		"settings": map[string]any{"batch_size": 1, "max_retries": 3}, "dead_letter_queue": "jobs-dlq",
	}
	if r := e.json("POST", acct+"/queues/"+list[0].ID+"/consumers", tok, consumer); !r.Success {
		t.Fatalf("consumer: %+v", r.Errors)
	}

	var q queueView
	r = e.do("GET", "/homeflare/v1/queues/jobs", tok, nil, "")
	if err := json.Unmarshal(r.Result, &q); err != nil {
		t.Fatalf("get: %s", r.Result)
	}
	if q.App != "worker-a" || len(q.Producers) != 1 || q.Producers[0].Binding != "QUEUE" || q.Consumer == nil || q.Consumer.Script != "worker-a" {
		t.Errorf("queue = %+v", q)
	}
	var info struct{ BacklogCount int }
	if json.Unmarshal(q.Info, &info); info.BacklogCount != 2 {
		t.Errorf("info = %s (%s)", q.Info, q.InfoError)
	}
	var dlq queueView
	json.Unmarshal(e.do("GET", "/homeflare/v1/queues/jobs-dlq", tok, nil, "").Result, &dlq)
	if len(dlq.DLQFor) != 1 || dlq.DLQFor[0] != "jobs" {
		t.Errorf("dead letter sources = %v", dlq.DLQFor)
	}

	var peek struct{ Messages []struct{ ID string } }
	if r := e.do("GET", "/homeflare/v1/queues/jobs/messages?limit=5", tok, nil, ""); json.Unmarshal(r.Result, &peek) != nil || len(peek.Messages) != 1 {
		t.Errorf("peek: %s", r.Result)
	}
	if r := e.json("POST", "/homeflare/v1/queues/jobs/pause", tok, nil); !r.Success {
		t.Errorf("pause: %+v", r.Errors)
	}
	if r := e.json("POST", "/homeflare/v1/queues/jobs/explode", tok, nil); r.Status != 404 {
		t.Errorf("unknown action: %d", r.Status)
	}
	if r := e.do("GET", "/homeflare/v1/queues/nope", tok, nil, ""); r.Status != 404 {
		t.Errorf("missing queue: %d", r.Status)
	}
	want := []string{"worker-a jobs info", "worker-a jobs-dlq info", "worker-a jobs peek", "worker-a jobs pause"}
	if len(e.rt.queueOps) != len(want) {
		t.Errorf("ops = %v", e.rt.queueOps)
	}
}

// TestMediaPage: off without CELLD_MEDIA_URL; on, it reads the service's
// stats and lists the Workers that bind it.
func TestMediaPage(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	t.Setenv("CELLD_MEDIA_URL", "")
	var v mediaView
	json.Unmarshal(e.do("GET", "/homeflare/v1/media", tok, nil, "").Result, &v)
	if v.Enabled || v.Reachable {
		t.Errorf("off: %+v", v)
	}

	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/stats" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"running":0,"modes":{"frame":{"jobs":3}},"recent":[],"settings":{"max_input_mb":1024}}`))
	}))
	defer service.Close()
	t.Setenv("CELLD_MEDIA_URL", service.URL)
	e.rt.features = []string{"media", "version-metadata"}
	json.Unmarshal(e.do("GET", "/homeflare/v1/media", tok, nil, "").Result, &v)
	if !v.Enabled || !v.Reachable || !v.CelldBinding || len(v.Stats) == 0 {
		t.Errorf("on: %+v", v)
	}
}
