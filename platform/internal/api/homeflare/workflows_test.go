package homeflare

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// TestWorkflowsWranglerDeploy follows `wrangler deploy` for a Worker with a
// Workflow (like Diffinery): look it up (10200 = new), upload the script
// with the binding, register it, then the describe and instance commands.
func TestWorkflowsWranglerDeploy(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	acct := "/client/v4/accounts/" + e.accountID(tok)

	if r := e.do("GET", acct+"/workflows/diffinery-run", tok, nil, ""); r.Status != 404 || len(r.Errors) == 0 || r.Errors[0].Code != 10200 {
		t.Fatalf("lookup before deploy: %d %+v", r.Status, r.Errors)
	}
	put := map[string]any{"script_name": "diffinery", "class_name": "RunWorkflow"}
	if r := e.json("PUT", acct+"/workflows/diffinery-run", tok, put); r.Status != 404 {
		t.Fatalf("register before the Worker exists: %d", r.Status)
	}

	meta := map[string]any{
		"main_module": "index.js", "compatibility_date": "2026-11-01",
		"bindings": []map[string]any{
			{"name": "RUN_WORKFLOW", "type": "workflow", "workflow_name": "diffinery-run", "class_name": "RunWorkflow"},
			{"name": "RL_AUTH", "type": "ratelimit", "namespace_id": "1001", "simple": map[string]any{"limit": 20, "period": 60}},
			{"name": "EMAIL", "type": "send_email", "allowed_sender_addresses": []string{"n@example.com"}},
		},
	}
	body, ct := scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/diffinery", tok, body, ct); !r.Success {
		t.Fatalf("upload: %+v", r.Errors)
	}
	var cfg map[string]any
	b, _ := os.ReadFile(filepath.Join(e.lastBuild(t, "diffinery"), "wrangler.json"))
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if wf, _ := json.Marshal(cfg["workflows"]); string(wf) != `[{"binding":"RUN_WORKFLOW","class_name":"RunWorkflow","name":"diffinery-run"}]` {
		t.Fatalf("celld config workflows: %s", wf)
	}
	if rl, _ := json.Marshal(cfg["ratelimits"]); string(rl) != `[{"name":"RL_AUTH","namespace_id":"1001","simple":{"limit":20,"period":60}}]` {
		t.Fatalf("ratelimits: %s", rl)
	}
	if em, _ := json.Marshal(cfg["send_email"]); string(em) != `[{"allowed_sender_addresses":["n@example.com"],"name":"EMAIL"}]` {
		t.Fatalf("send_email: %s", em)
	}

	if r := e.json("PUT", acct+"/workflows/diffinery-run", tok, put); !r.Success {
		t.Fatalf("register: %+v", r.Errors)
	}
	if r := e.json("PUT", acct+"/workflows/diffinery-run", tok, put); !r.Success {
		t.Fatalf("register again (every deploy does): %+v", r.Errors)
	}
	var got struct {
		Name   string `json:"name"`
		Script string `json:"script_name"`
		Class  string `json:"class_name"`
	}
	r := e.do("GET", acct+"/workflows/diffinery-run", tok, nil, "")
	if err := json.Unmarshal(r.Result, &got); err != nil || got.Script != "diffinery" || got.Class != "RunWorkflow" {
		t.Fatalf("get: %s", r.Result)
	}
	if r := e.do("GET", acct+"/workflows", tok, nil, ""); !r.Success || r.Info == nil || r.Info.Count != 1 {
		t.Fatalf("list: %s", r.Result)
	}
	if r := e.do("GET", acct+"/workflows/diffinery-run/versions", tok, nil, ""); !r.Success {
		t.Fatalf("versions: %+v", r.Errors)
	}
	if r := e.do("GET", acct+"/workflows/diffinery-run/instances", tok, nil, ""); r.Status != 400 {
		t.Fatalf("instances: %d", r.Status)
	}

	// Another Worker can't take it over; schedules aren't run by celld.
	body, ct = scriptUpload(t, map[string]any{"main_module": "index.js"}, map[string]string{"index.js": "export default {}"})
	e.upload("PUT", acct+"/workers/scripts/other", tok, body, ct)
	if r := e.json("PUT", acct+"/workflows/diffinery-run", tok, map[string]any{"script_name": "other", "class_name": "X"}); r.Status != 409 {
		t.Fatalf("takeover: %d", r.Status)
	}
	sched := map[string]any{"script_name": "diffinery", "class_name": "W", "schedules": []map[string]string{{"cron": "* * * * *"}}}
	if r := e.json("PUT", acct+"/workflows/scheduled", tok, sched); r.Status != 400 {
		t.Fatalf("schedules: %d", r.Status)
	}

	if r := e.do("DELETE", acct+"/workflows/diffinery-run", tok, nil, ""); !r.Success {
		t.Fatalf("delete: %+v", r.Errors)
	}
	e.st.View(func(st store.State) {
		if len(st.Workflows) != 0 {
			t.Fatalf("still registered: %+v", st.Workflows)
		}
	})
}
