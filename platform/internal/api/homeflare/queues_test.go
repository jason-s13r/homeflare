package homeflare

import (
	"encoding/json"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// TestQueuesWranglerDeploy follows `wrangler deploy` for a Worker that
// produces to and consumes its own queue (like palm): create the queue, look
// it up, upload the script, register the consumer.
func TestQueuesWranglerDeploy(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	acct := "/client/v4/accounts/" + e.accountID(tok)

	if r := e.do("GET", acct+"/queues?name=palm-staging&page=1", tok, nil, ""); !r.Success || string(r.Result) != "[]" || r.Info == nil || r.Info.TotalPages != 1 {
		t.Fatalf("empty list: %s %+v", r.Result, r.Errors)
	}
	if r := e.json("POST", acct+"/queues", tok, map[string]string{"queue_name": "palm-staging"}); !r.Success {
		t.Fatalf("create: %+v", r.Errors)
	}
	if r := e.json("POST", acct+"/queues", tok, map[string]string{"queue_name": "palm-staging"}); r.Status != 409 {
		t.Fatalf("create twice: %d", r.Status)
	}
	if r := e.json("POST", acct+"/queues", tok, map[string]string{"queue_name": "Bad Name"}); r.Status != 400 {
		t.Fatalf("bad name: %d", r.Status)
	}
	var list []struct {
		ID        string `json:"queue_id"`
		Name      string `json:"queue_name"`
		Consumers []struct {
			ID     string `json:"consumer_id"`
			Script string `json:"script"`
		} `json:"consumers"`
	}
	get := func() {
		t.Helper()
		r := e.do("GET", acct+"/queues?name=palm-staging&name=missing&page=1", tok, nil, "")
		list = nil
		if err := json.Unmarshal(r.Result, &list); err != nil || len(list) != 1 {
			t.Fatalf("lookup: %s", r.Result)
		}
	}
	get()

	meta := map[string]any{
		"main_module": "index.js", "compatibility_date": "2026-11-01",
		"bindings": []map[string]any{
			{"name": "QUEUE", "type": "queue", "queue_name": "palm-staging"},
			// A database id from the project's Cloudflare account.
			{"name": "DB", "type": "d1", "id": "a34ddc76-6aaf-4ece-bd52-8bedbc10b95c"},
		},
	}
	body, ct := scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/palm-staging", tok, body, ct); !r.Success {
		t.Fatalf("upload: %+v", r.Errors)
	}
	e.st.View(func(st store.State) {
		if db := st.FindD1("a34ddc76-6aaf-4ece-bd52-8bedbc10b95c"); db == nil || db.App != "palm-staging" {
			t.Error("foreign D1 id not registered for the Worker")
		}
	})
	deploys := len(e.rt.deployed)
	if len(e.rt.deployed[deploys-1].QueueConsumers) != 0 {
		t.Fatal("consumer before it was registered")
	}

	consumer := map[string]any{
		"type": "worker", "script_name": "palm-staging",
		"settings": map[string]any{"batch_size": 1, "max_retries": 5},
	}
	if r := e.json("POST", acct+"/queues/"+list[0].ID+"/consumers", tok, consumer); !r.Success {
		t.Fatalf("consumer: %+v", r.Errors)
	}
	if len(e.rt.deployed) != deploys+1 {
		t.Fatalf("registering the consumer didn't redeploy (%d deploys)", len(e.rt.deployed))
	}
	got := e.rt.deployed[len(e.rt.deployed)-1].QueueConsumers
	if len(got) != 1 || got[0]["queue"] != "palm-staging" || got[0]["max_batch_size"] != 1 || got[0]["max_retries"] != 5 {
		t.Fatalf("consumer config: %+v", got)
	}

	// The next deploy: the upload includes the consumer, and Wrangler's PUT
	// with the same settings changes nothing.
	body, ct = scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/palm-staging", tok, body, ct); !r.Success {
		t.Fatalf("upload 2: %+v", r.Errors)
	}
	if got := e.rt.deployed[len(e.rt.deployed)-1].QueueConsumers; len(got) != 1 {
		t.Fatalf("second upload lost the consumer: %+v", got)
	}
	get()
	if len(list[0].Consumers) != 1 || list[0].Consumers[0].Script != "palm-staging" {
		t.Fatalf("consumers: %+v", list[0])
	}
	deploys = len(e.rt.deployed)
	if r := e.json("PUT", acct+"/queues/"+list[0].ID+"/consumers/"+list[0].Consumers[0].ID, tok, consumer); !r.Success || len(e.rt.deployed) != deploys {
		t.Fatalf("unchanged PUT: %+v, %d deploys", r.Errors, len(e.rt.deployed)-deploys)
	}

	// The queue lives with palm-staging: another Worker can't consume it,
	// or produce to it.
	other := map[string]any{"type": "worker", "script_name": "someone-else"}
	if r := e.json("POST", acct+"/queues/"+list[0].ID+"/consumers", tok, other); r.Status != 400 {
		t.Fatalf("other consumer: %d %+v", r.Status, r.Errors)
	}
	body, ct = scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/someone-else", tok, body, ct); r.Success {
		t.Fatal("another Worker produced to palm-staging's queue")
	}

	if r := e.do("DELETE", acct+"/queues/"+list[0].ID+"/consumers/"+list[0].Consumers[0].ID, tok, nil, ""); !r.Success {
		t.Fatalf("delete consumer: %+v", r.Errors)
	}
	if got := e.rt.deployed[len(e.rt.deployed)-1].QueueConsumers; len(got) != 0 {
		t.Fatalf("consumer still deployed: %+v", got)
	}
}

// A queue belongs to the account that made it: another pool's account
// neither lists nor deletes it (queue names are Homeflare-wide).
func TestQueuesStayInTheirAccount(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if err := e.st.Update(func(st *store.State) error {
		st.Pools = append(st.Pools,
			store.Pool{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "one", Runtime: "workerd", Instances: 1},
			store.Pool{ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "two", Runtime: "workerd", Instances: 1})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	one, two := "/client/v4/accounts/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "/client/v4/accounts/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	r := e.json("POST", one+"/queues", tok, map[string]string{"queue_name": "mine"})
	if !r.Success {
		t.Fatalf("create: %+v", r.Errors)
	}
	var q struct {
		ID string `json:"queue_id"`
	}
	_ = json.Unmarshal(r.Result, &q)
	if r := e.do("GET", one+"/queues", tok, nil, ""); !r.Success || !json.Valid(r.Result) || string(r.Result) == "[]" {
		t.Fatalf("own list: %s", r.Result)
	}
	if r := e.do("GET", two+"/queues", tok, nil, ""); string(r.Result) != "[]" {
		t.Fatalf("another pool lists it: %s", r.Result)
	}
	if r := e.do("DELETE", two+"/queues/"+q.ID, tok, nil, ""); r.Status != 404 {
		t.Fatalf("another pool deletes it: %d", r.Status)
	}
	if r := e.do("DELETE", one+"/queues/"+q.ID, tok, nil, ""); !r.Success {
		t.Fatalf("own delete: %+v", r.Errors)
	}
}

func TestConsumerClaimsOwnerlessDeadLetterQueue(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	var acct string
	e.st.View(func(st store.State) { acct = "/client/v4/accounts/" + st.Account.ID })
	for _, n := range []string{"work", "work-dlq"} {
		if r := e.json("POST", acct+"/queues", tok, map[string]string{"queue_name": n}); !r.Success {
			t.Fatalf("create %s: %+v", n, r.Errors)
		}
	}
	var id string
	e.st.View(func(st store.State) { id = st.FindQueue("work").ID })
	e.json("POST", acct+"/queues/"+id+"/consumers", tok, map[string]any{"script_name": "w", "dead_letter_queue": "work-dlq"})
	e.st.View(func(st store.State) {
		if got := st.FindQueue("work-dlq").App; got != "w" {
			t.Fatalf("dead-letter queue owner = %q, want w", got)
		}
	})
}
