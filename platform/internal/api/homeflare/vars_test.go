package homeflare

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVars(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if r := e.do("POST", "/homeflare/v1/apps/hello/deployments", tok, helloProject(t), "application/gzip"); !r.Success {
		t.Fatalf("deploy: %+v", r.Errors)
	}
	n := len(e.rt.deployed)

	r := e.json("PUT", "/homeflare/v1/apps/hello/vars/TIP_URL", tok, map[string]any{"value": "off"})
	if !r.Success || len(e.rt.deployed) != n+1 || r.Messages == nil {
		t.Fatalf("put var: %+v (deploys %d -> %d)", r, n, len(e.rt.deployed))
	}
	if got := e.rt.deployed[n].Vars["TIP_URL"]; got != "off" {
		t.Fatalf("var not passed to the runtime: %v", e.rt.deployed[n].Vars)
	}
	if r := e.json("PUT", "/homeflare/v1/apps/hello/vars/LIMITS", tok, map[string]any{"type": "json", "value": map[string]int{"max": 4}}); !r.Success {
		t.Fatalf("json var: %+v", r.Errors)
	}
	if got := e.rt.deployed[len(e.rt.deployed)-1].Vars["LIMITS"]; got != `{"max":4}` {
		t.Fatalf("json var as text: %v", got)
	}
	if r := e.json("PUT", "/homeflare/v1/apps/hello/vars/1BAD", tok, map[string]any{"value": "x"}); r.Status != 400 {
		t.Fatalf("bad name: %d", r.Status)
	}
	if r := e.json("PUT", "/homeflare/v1/apps/hello/vars/X", tok, map[string]any{"value": 3}); r.Status != 400 {
		t.Fatalf("non-string plain_text: %d", r.Status)
	}

	// Names can't clash with secrets, either way round.
	acct := "/client/v4/accounts/" + e.accountID(tok)
	if r := e.json("PUT", acct+"/workers/scripts/hello/secrets", tok, map[string]string{"name": "TIP_URL", "text": "x", "type": "secret_text"}); r.Status != 400 {
		t.Fatalf("secret over var: %d %+v", r.Status, r.Errors)
	}

	var app struct {
		Vars []struct{ Name, Type, Value string }
	}
	_ = json.Unmarshal(e.do("GET", "/homeflare/v1/apps/hello", tok, nil, "").Result, &app)
	if len(app.Vars) != 2 || app.Vars[0].Name != "LIMITS" || app.Vars[1].Value != "off" {
		t.Fatalf("app vars: %+v", app.Vars)
	}
	if r := e.do("DELETE", "/homeflare/v1/apps/hello/vars/LIMITS", tok, nil, ""); !r.Success {
		t.Fatalf("delete: %+v", r.Errors)
	}
	if r := e.do("DELETE", "/homeflare/v1/apps/hello/vars/LIMITS", tok, nil, ""); r.Status != 404 {
		t.Fatalf("delete again: %d", r.Status)
	}

	// A Wrangler upload with keep_vars keeps TIP_URL; without it, the
	// upload's vars replace the app's.
	upload := func(keep bool) {
		meta := map[string]any{"main_module": "index.js", "bindings": []map[string]any{{"name": "KEEP_DAYS", "type": "plain_text", "text": "30"}}}
		if keep {
			meta["keep_bindings"] = []string{"plain_text", "json"}
		}
		body, ct := scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
		if r := e.upload("PUT", acct+"/workers/scripts/hello", tok, body, ct); !r.Success {
			t.Fatalf("upload: %+v", r.Errors)
		}
	}
	upload(true)
	if v := e.rt.deployed[len(e.rt.deployed)-1].Vars; v["TIP_URL"] != "off" || v["KEEP_DAYS"] != "30" {
		t.Fatalf("keep_vars: %v", v)
	}
	r = e.do("GET", acct+"/workers/scripts/hello/settings", tok, nil, "")
	if !strings.Contains(string(r.Result), `"name":"TIP_URL"`) {
		t.Fatalf("settings lack the var: %s", r.Result)
	}
	upload(false)
	if v := e.rt.deployed[len(e.rt.deployed)-1].Vars; v["TIP_URL"] != nil || v["KEEP_DAYS"] != "30" {
		t.Fatalf("without keep_vars: %v", v)
	}
}
