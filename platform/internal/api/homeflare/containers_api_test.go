package homeflare

import (
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api/cloudflare"
	"github.com/jason-s13r/homeflare/platform/internal/registry"
)

// TestContainersWranglerDeploy follows `wrangler deploy` with a container:
// account limits, registry credentials, the Worker upload, the Durable
// Object namespace lookup, then creating and changing the application.
func TestContainersWranglerDeploy(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	acct := "/client/v4/accounts/" + e.accountID(tok)

	if r := e.do("GET", acct+"/containers/me", tok, nil, ""); r.Status != 400 {
		t.Fatalf("containers off: %d", r.Status)
	}
	up, _ := url.Parse("http://homeflare-registry:5000")
	e.deps.Registry = &registry.Service{Upstream: up, Host: "registry.homeflare.test", Key: []byte("k"), Store: e.st, Now: time.Now}

	var me struct {
		External string `json:"external_account_id"`
		Limits   struct {
			Disk int `json:"disk_mb_per_deployment"`
		} `json:"limits"`
	}
	r := e.do("GET", acct+"/containers/me", tok, nil, "")
	if err := json.Unmarshal(r.Result, &me); err != nil || me.External == "" || me.Limits.Disk == 0 {
		t.Fatalf("me: %s", r.Result)
	}
	if r := e.json("POST", acct+"/containers/registries/registry.cloudflare.com/credentials", tok, map[string]any{"permissions": []string{"push"}}); r.Status != 404 {
		t.Fatalf("Cloudflare's registry: %d", r.Status)
	}
	var cred struct{ Username, Password string }
	r = e.json("POST", acct+"/containers/registries/registry.homeflare.test/credentials", tok, map[string]any{"expiration_minutes": 15, "permissions": []string{"push", "pull"}})
	if err := json.Unmarshal(r.Result, &cred); err != nil || cred.Password == "" {
		t.Fatalf("credentials: %s", r.Result)
	}

	meta := map[string]any{
		"main_module": "index.js", "compatibility_date": "2026-11-01",
		"bindings":   []map[string]any{{"name": "RUNNER", "type": "durable_object_namespace", "class_name": "RunnerContainer"}},
		"migrations": map[string]any{"new_tag": "v1", "steps": []map[string]any{{"new_sqlite_classes": []string{"RunnerContainer"}}}},
	}
	body, ct := scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/diffinery", tok, body, ct); !r.Success {
		t.Fatalf("upload: %+v", r.Errors)
	}
	var nss []struct{ ID, Script, Class string }
	r = e.do("GET", acct+"/workers/durable_objects/namespaces", tok, nil, "")
	_ = json.Unmarshal(r.Result, &nss)
	nsID := ""
	for _, n := range nss {
		if n.Script == "diffinery" && n.Class == "RunnerContainer" {
			nsID = n.ID
		}
	}
	if nsID == "" {
		t.Fatalf("namespaces: %s", r.Result)
	}

	cloudflare.ContainerQuiet = 20 * time.Millisecond
	_, deploys := e.rt.lastDeploy()
	app := map[string]any{
		"name": "diffinery-runnercontainer", "max_instances": 100, "instances": 0,
		"configuration":   map[string]any{"image": "registry.homeflare.test/" + me.External + "/diffinery-runner:abc", "instance_type": "standard-4"},
		"durable_objects": map[string]any{"namespace_id": nsID},
	}
	if r := e.json("POST", acct+"/containers/applications", tok, map[string]any{"name": "x", "configuration": map[string]any{"image": "docker.io/library/nginx"}, "durable_objects": map[string]any{"namespace_id": nsID}}); r.Status != 400 {
		t.Fatalf("image elsewhere: %d", r.Status)
	}
	r = e.json("POST", acct+"/containers/applications", tok, app)
	if !r.Success {
		t.Fatalf("create: %+v", r.Errors)
	}
	var created struct{ ID string }
	_ = json.Unmarshal(r.Result, &created)
	if !waitDeploys(e, deploys+1) {
		t.Fatal("creating the application didn't redeploy the Worker")
	}
	last, _ := e.rt.lastDeploy()
	got := last.Containers
	if b, _ := json.Marshal(got); string(b) != `[{"class_name":"RunnerContainer","image":"registry.homeflare.test/`+me.External+`/diffinery-runner:abc","instance_type":"standard-4","max_instances":100}]` {
		t.Fatalf("containers entries: %s", b)
	}
	if r := e.json("POST", acct+"/containers/applications", tok, app); r.Status != 409 {
		t.Fatalf("twice: %d", r.Status)
	}

	// The next deploy: an unchanged PATCH doesn't redeploy; a new image does.
	_, deploys = e.rt.lastDeploy()
	if r := e.json("PATCH", acct+"/containers/applications/"+created.ID, tok, map[string]any{"configuration": map[string]any{"image": "registry.homeflare.test/" + me.External + "/diffinery-runner:abc", "instance_type": "standard-4"}}); !r.Success || waitDeploys(e, deploys+1) {
		t.Fatalf("unchanged modify: %+v", r.Errors)
	}
	if r := e.json("PATCH", acct+"/containers/applications/"+created.ID, tok, map[string]any{"configuration": map[string]any{"image": me.External + "/diffinery-runner:def"}}); !r.Success || !waitDeploys(e, deploys+1) {
		t.Fatalf("modify: %+v", r.Errors)
	}
	r = e.json("POST", acct+"/containers/applications/"+created.ID+"/rollouts", tok, map[string]any{"strategy": "rolling", "kind": "full_auto", "step_percentage": 100, "target_configuration": map[string]any{"image": me.External + "/diffinery-runner:def"}})
	var ro struct{ ID, Status string }
	if err := json.Unmarshal(r.Result, &ro); err != nil || ro.Status != "completed" {
		t.Fatalf("rollout: %s", r.Result)
	}
	var list []struct {
		Rollout *string `json:"active_rollout_id"`
		Config  struct {
			Image string `json:"image"`
		} `json:"configuration"`
	}
	r = e.do("GET", acct+"/containers/applications", tok, nil, "")
	if err := json.Unmarshal(r.Result, &list); err != nil || len(list) != 1 || list[0].Rollout != nil || list[0].Config.Image != "registry.homeflare.test/"+me.External+"/diffinery-runner:def" {
		t.Fatalf("list: %s", r.Result)
	}
	_, before := e.rt.lastDeploy()
	if r := e.do("DELETE", acct+"/containers/applications/"+created.ID, tok, nil, ""); !r.Success || !waitDeploys(e, before+1) || func() bool { l, _ := e.rt.lastDeploy(); return len(l.Containers) != 0 }() {
		t.Fatalf("delete: %+v", r.Errors)
	}
}

// waitDeploys reports whether the runtime has had n deploys within a
// moment (container changes redeploy once they stop coming).
func waitDeploys(e *env, n int) bool {
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if _, got := e.rt.lastDeploy(); got >= n {
			return true
		}
	}
	return false
}
