package pool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStrEscapes(t *testing.T) {
	got := str("a\"b\\c\nd\x01é")
	want := `"a\"b\\c\nd\x01é"`
	if got != want {
		t.Fatalf("str: got %s want %s", got, want)
	}
}

func TestBaseConfigRoutesAndCluster(t *testing.T) {
	b := BaseConfig(Base{
		Bucket:    "s3://homeflare-pool-default",
		Routes:    []Route{{App: "zeta"}, {App: "alpha", Assets: true}},
		Telemetry: "http://homeflare:8787/otlp/tail",
		Tokens:    map[string]string{"alpha": "t1"},
		Hosts:     []string{"b.example.com", "a.example.com"},
	})
	for _, want := range []string{
		`(name = "APP_0", service = "alpha-assets")`,
		`(name = "APP_1", service = "zeta")`,
		`"{\"alpha\":\"APP_0\",\"zeta\":\"APP_1\"}"`,
		`cluster = (bucket = "s3://homeflare-pool-default", address = "0.0.0.0:7000")`,
		`(name = "platform", external = (address = "homeflare:8787", http = ()))`,
		`uniqueKey = "hf-d1"`,
		`"[\"a.example.com\",\"b.example.com\"]"`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("base config lacks %s\n%s", want, b)
		}
	}
}

func TestAppConfigBindings(t *testing.T) {
	c, err := AppConfig(App{
		Name:              "tessera",
		Modules:           []Module{{Name: "index.js", File: "index.js", Kind: "esModule"}},
		CompatibilityDate: "2026-10-01",
		Vars:              map[string]any{"KEEP_DAYS": "30", "LIMITS": map[string]any{"n": 1}},
		Secrets:           map[string]string{"TOKEN": "s3cr\"t"},
		D1:                []Binding{{Name: "DB", ID: "d35f"}},
		R2:                []Binding{{Name: "ARCHIVE", ID: "tessera-archive"}},
		DOs:               []DOBinding{{Name: "GAMES", Class: "GameRoom"}, {Name: "OTHER", Class: "Room", Script: "palm"}},
		Classes:           []DOClass{{Name: "GameRoom", Key: "GameRoom", SQL: true}},
		Assets:            "/pool/apps/tessera/v1/assets",
		AssetsBinding:     "ASSETS",
		AssetsConfig:      map[string]any{"not_found_handling": "single-page-application"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`(name = "KEEP_DAYS", text = "30")`,
		`(name = "LIMITS", json = "{\"n\":1}")`,
		`(name = "TOKEN", text = "s3cr\"t")`,
		`innerBindings = [(name = "fetcher", service = "tessera-meter-0")]`,
		`(name = "TARGET", service = (name = "d1", props = (json = "{\"database\":\"d35f\"}")))`,
		`(name = "ARCHIVE", r2Bucket = "tessera-meter-1")`,
		`(name = "TARGET", service = (name = "r2", props = (json = "{\"bucket\":\"tessera-archive\"}")))`,
		`(name = "GAMES", durableObjectNamespace = "GameRoom")`,
		`(name = "OTHER", durableObjectNamespace = (serviceName = "palm", className = "Room"))`,
		`(className = "GameRoom", uniqueKey = "tessera-GameRoom", enableSql = true)`,
		`(name = "ASSETS", service = (name = "tessera-assets", entrypoint = "AssetWorker"))`,
		`(name = "tessera-assets", assets = (path = "/pool/apps/tessera/v1/assets"`,
		`globalOutbound = "egress"`,
		`tails = [(name = "tail", props = (json = "{\"app\":\"tessera\"}"))]`,
	} {
		if !strings.Contains(c, want) {
			t.Errorf("app config lacks %s\n%s", want, c)
		}
	}
}

func TestDOClassesFollowRenames(t *testing.T) {
	got, err := doClasses(map[string]any{"migrations": []any{
		map[string]any{"tag": "v1", "new_sqlite_classes": []any{"Room", "Old"}},
		map[string]any{"tag": "v2", "renamed_classes": []any{map[string]any{"from": "Room", "to": "Chamber"}}},
		map[string]any{"tag": "v3", "deleted_classes": []any{"Old"}, "new_classes": []any{"Kv"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := []DOClass{{Name: "Chamber", Key: "Room", SQL: true}, {Name: "Kv", Key: "Kv", SQL: false}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %+v want %+v", got, want)
		}
	}
}

// TestWriteExample writes an example pool to $POOL_EXAMPLE_DIR, to run with
// real workerd by hand.
func TestWriteExample(t *testing.T) {
	dir := os.Getenv("POOL_EXAMPLE_DIR")
	if dir == "" {
		t.Skip("POOL_EXAMPLE_DIR not set")
	}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(dir, 0o755))
	for name, body := range map[string]string{
		"base.capnp": BaseConfig(Base{Bucket: "s3://hf-pool-proto", Routes: []Route{{App: "alpha", Assets: true}, {App: "beta"}},
			Telemetry: os.Getenv("POOL_EXAMPLE_TELEMETRY"), Usage: os.Getenv("POOL_EXAMPLE_USAGE"), UsageToken: "tok-pool", KV: []string{"shared-kv"}, R2: []string{"shared-files"}, Tokens: map[string]string{"alpha": "tok-a", "beta": "tok-b"}}),
		"router.js": routerJS, "tail.js": tailJS, "egress.js": egressJS, "admin.js": adminJS, "sink.js": sinkJS,
	} {
		must(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	for _, app := range []string{"alpha", "beta"} {
		ad := filepath.Join(dir, "apps", app, "v1")
		must(os.MkdirAll(filepath.Join(ad, "assets"), 0o755))
		must(os.WriteFile(filepath.Join(ad, "index.js"), []byte(exampleWorker), 0o644))
		must(os.WriteFile(filepath.Join(ad, "assets", "hello.txt"), []byte("static "+app+"\n"), 0o644))
		a := App{
			Name: app, Modules: []Module{{Name: "index.js", File: "index.js", Kind: "esModule"}},
			CompatibilityDate: "2026-01-01", Vars: map[string]any{"APP": app},
			D1: []Binding{{Name: "DB", ID: "shared-db"}}, KV: []Binding{{Name: "KV", ID: "shared-kv"}},
			R2:  []Binding{{Name: "FILES", ID: "shared-files"}},
			DOs: []DOBinding{{Name: "COUNTER", Class: "Counter"}}, Classes: []DOClass{{Name: "Counter", Key: "Counter", SQL: true}},
		}
		if app == "alpha" {
			a.Assets, a.AssetsBinding = "/pool/apps/alpha/v1/assets", "ASSETS"
		}
		c, err := AppConfig(a)
		must(err)
		must(os.WriteFile(filepath.Join(ad, "app.capnp"), []byte(c), 0o644))
	}
}

const exampleWorker = `import { DurableObject } from "cloudflare:workers";
export class Counter extends DurableObject {
  async fetch() {
    const n = ((await this.ctx.storage.get("n")) ?? 0) + 1;
    await this.ctx.storage.put("n", n);
    return new Response(String(n));
  }
}
export default {
  async fetch(req, env) {
    const u = new URL(req.url), op = u.pathname.split("/")[1], q = (k) => u.searchParams.get(k);
    switch (op) {
      case "counter": return env.COUNTER.get(env.COUNTER.idFromName("c")).fetch(req);
      case "d1init": await env.DB.exec("CREATE TABLE IF NOT EXISTS t (v TEXT, by TEXT)"); return new Response("ok");
      case "d1add": await env.DB.prepare("INSERT INTO t VALUES (?, ?)").bind(q("v"), env.APP).run(); return new Response("ok");
      case "d1list": return Response.json((await env.DB.prepare("SELECT * FROM t").all()).results);
      case "kvput": await env.KV.put(q("k"), q("v")); return new Response("ok");
      case "kvget": return new Response(String(await env.KV.get(q("k"))));
      case "r2put": await env.FILES.put(q("k"), q("v")); return new Response("ok");
      case "r2get": { const o = await env.FILES.get(q("k")); return new Response(o ? await o.text() : "null"); }
      case "log": console.log("hello from", env.APP); return new Response("logged");
      case "throw": throw new Error("boom from " + env.APP);
      case "fetch": { try { const r = await fetch(q("url")); return new Response("status " + r.status); } catch (e) { return new Response("blocked: " + e.message); } }
    }
    return new Response("app " + env.APP);
  },
};
`

func TestAppConfigDoor(t *testing.T) {
	a := App{
		Name: "game", Modules: []Module{{Name: "index.js", File: "index.js"}}, CompatibilityDate: "2026-01-01",
		Classes: []DOClass{{Name: "Room", Key: "Room", SQL: true}}, Door: "k3y",
	}
	text, err := AppConfig(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`modules = [(name = "__homeflare_door.js", esModule = `,
		`(name = "index.js", esModule = embed "index.js")`,
		`(name = "__HOMEFLARE_DOORRoom", durableObjectNamespace = "Room")`,
		`(name = "__HOMEFLARE_DOOR", text = "k3y")`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in\n%s", want, text)
		}
	}
	m := DoorModule("index.js", a.Classes)
	for _, want := range []string{`import * as app from "./index.js";`, `export * from "./index.js";`, "export class Room extends app.Room {"} {
		if !strings.Contains(m, want) {
			t.Errorf("missing %s in the door", want)
		}
	}
	// Without the key, or with a main module that isn't an ES module, there's no door.
	a.Door = ""
	if text, _ := AppConfig(a); strings.Contains(text, "__homeflare_door") {
		t.Error("a door without a key")
	}
	a.Door, a.Modules[0].Kind = "k3y", "commonJsModule"
	if text, _ := AppConfig(a); strings.Contains(text, "__homeflare_door") {
		t.Error("a door in front of a CommonJS module")
	}
	if _, err := AppConfig(App{Name: "x", Modules: []Module{{Name: "index.js", File: "index.js"}}, Classes: []DOClass{{Name: "a-b"}}, Door: "k"}); err == nil {
		t.Error("a class name that isn't a JavaScript name")
	}
}

// The apps' Cache API is the pool's shared cache.
func TestCache(t *testing.T) {
	if b := BaseConfig(Base{Bucket: "s3://b"}); !strings.Contains(b, `(name = "cache", cache = (path = "/data/cache"))`) {
		t.Errorf("no cache service in\n%s", b)
	}
	text, err := AppConfig(App{Name: "a", Modules: []Module{{Name: "index.js", File: "index.js"}}, CompatibilityDate: "2026-01-01"})
	if err != nil || !strings.Contains(text, `cacheApiOutbound = "cache"`) {
		t.Errorf("no cacheApiOutbound (%v) in\n%s", err, text)
	}
}

// Service bindings, rate limits and cron triggers: bindings to the pool's
// Workers, and the bundled rate limit and cron Workers in the deployment.
func TestAppConfigServicesLimitsCrons(t *testing.T) {
	a := App{
		Name: "shop", Modules: []Module{{Name: "index.js", File: "index.js"}}, CompatibilityDate: "2026-01-01",
		Services:   []ServiceBinding{{Name: "AUTH", Service: "auth"}, {Name: "ADMIN", Service: "auth", Entrypoint: "Admin"}},
		RateLimits: []RateLimit{{Name: "LIMIT", Namespace: "1001", Limit: 100, Period: 60}},
		Crons:      []string{"*/5 * * * *"},
	}
	text, err := AppConfig(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`(name = "AUTH", service = "auth")`,
		`(name = "ADMIN", service = (name = "auth", entrypoint = "Admin"))`,
		`(name = "LIMIT", service = (name = "shop-ratelimit", entrypoint = "RateLimit", props = (json = "{\"limit\":100,\"namespace\":\"1001\",\"period\":60}")))`,
		`(name = "shop-ratelimit", worker = (`, `bundled = "/workerd/ratelimit.js"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in\n%s", want, text)
		}
	}
	if strings.Contains(text, "cron.js") {
		t.Error("a cron Worker in the deployment: workerd arms only the base config's")
	}
	base := BaseConfig(Base{Bucket: "s3://b", Crons: map[string][]string{"shop": a.Crons}})
	for _, want := range []string{
		`(name = "shop-cron", worker = (`, `bundled = "/workerd/cron.js"`,
		`uniqueKey = "shop-cron-Schedule"`, `(name = "CRONS", json = "{\"app\":[\"*/5 * * * *\"]}")`, `(name = "app", service = "shop")`,
	} {
		if !strings.Contains(base, want) {
			t.Errorf("missing %s in the base config", want)
		}
	}
}

// Queues: producers bind the pool's queues Worker with the queue in props;
// the base config delivers each queue to its consumer.
func TestQueues(t *testing.T) {
	a, err := appFromConfig("shop", map[string]any{"queues": map[string]any{
		"producers": []any{map[string]any{"binding": "JOBS", "queue": "jobs"}},
		"consumers": []any{map[string]any{"queue": "jobs", "max_batch_size": float64(5)}},
	}})
	if err != nil || len(a.Producers) != 1 || len(a.Consumers) != 1 || a.Consumers[0].Settings["maxBatchSize"] != float64(5) {
		t.Fatalf("%+v %v", a, err)
	}
	a.Modules = []Module{{Name: "index.js", File: "index.js"}}
	text, err := AppConfig(a)
	if err != nil || !strings.Contains(text, `(name = "JOBS", queue = (name = "queues", props = (json = "{\"queue\":\"jobs\"}")))`) {
		t.Errorf("producer (%v):\n%s", err, text)
	}
	base := BaseConfig(Base{Bucket: "s3://b", Consumers: map[string]PoolConsumer{"jobs": {App: "shop", Settings: a.Consumers[0].Settings}}})
	for _, want := range []string{
		`(name = "queues", worker = (`, `bundled = "/workerd/queues.js"`, `uniqueKey = "hf-queues"`,
		`(name = "CONSUMER_0", service = "shop")`,
		`(name = "CONSUMERS", json = "{\"jobs\":{\"consumer\":\"CONSUMER_0\",\"maxBatchSize\":5}}")`,
	} {
		if !strings.Contains(base, want) {
			t.Errorf("missing %s in the base config", want)
		}
	}
	if _, err := appFromConfig("x", map[string]any{"queues": map[string]any{"consumers": []any{map[string]any{"queue": "q", "type": "http_pull"}}}}); err == nil {
		t.Error("a pull consumer")
	}
}

// Workflows: the app's own run on its engine in the deployment; a binding to
// another pool Worker's goes to that Worker's engine.
func TestWorkflows(t *testing.T) {
	a, err := appFromConfig("shop", map[string]any{"compatibility_date": "2026-10-01", "workflows": []any{
		map[string]any{"binding": "ORDERS", "name": "orders", "class_name": "OrderFlow", "limits": map[string]any{"steps": float64(50)}},
		map[string]any{"binding": "MAIL", "name": "mail", "class_name": "MailFlow", "script_name": "mailer"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	a.Modules = []Module{{Name: "index.js", File: "index.js"}}
	text, err := AppConfig(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`(name = "ORDERS", wrapped = (moduleName = "cloudflare-internal:workflows-api", innerBindings = [(name = "fetcher", service = (name = "shop-workflows", entrypoint = "WorkflowBinding", props = (json = "{\"workflow\":\"orders\"}")))]))`,
		`service = (name = "mailer-workflows", entrypoint = "WorkflowBinding"`,
		`workflowsEngine = (actorClass = (name = "shop-workflows", entrypoint = "Engine"), workflows = [(className = "OrderFlow", name = "orders"`,
		`(name = "shop-workflows", worker = (`, `bundled = "/workerd/workflows.js"`,
		`compatibilityFlags = ["workflows_preserve_non_retryable_error_message"]`,
		`(name = "workflow:orders", durableObjectNamespace = (className = "miniflare-workflows-orders", serviceName = "shop"))`,
		`(name = "WORKFLOWS", json = "{\"orders\":{\"steps\":50}}")`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in\n%s", want, text)
		}
	}
	if strings.Contains(text, `"workflow:mail"`) {
		t.Error("another Worker's Workflow on this engine")
	}
}

func TestLoaders(t *testing.T) {
	a, err := appFromConfig("x", map[string]any{"worker_loaders": []any{map[string]any{"binding": "LOADER"}}})
	if err != nil {
		t.Fatal(err)
	}
	a.Modules = []Module{{Name: "index.js", File: "index.js"}}
	if text, _ := AppConfig(a); !strings.Contains(text, `(name = "LOADER", workerLoader = ())`) {
		t.Errorf("no loader in\n%s", text)
	}
}

func TestSendEmail(t *testing.T) {
	a, err := appFromConfig("x", map[string]any{"send_email": []any{map[string]any{"name": "MAIL", "allowed_sender_addresses": []any{"a@b.c"}}}})
	if err != nil {
		t.Fatal(err)
	}
	a.Modules = []Module{{Name: "index.js", File: "index.js"}}
	if _, err := AppConfig(a); err == nil {
		t.Error("send_email without a relay")
	}
	a.EmailURL, a.EmailToken = "http://homeflare:8787/email/x", "tok"
	text, err := AppConfig(a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `(name = "MAIL", wrapped = (moduleName = "homeflare-internal:send-email"`) ||
		!strings.Contains(text, `(name = "config", json = "{\"allowed_sender_addresses\":[\"a@b.c\"]}")`) {
		t.Errorf("binding:\n%s", text)
	}
}

// A Workflow's schedules start instances through the app's bridge, from
// the app's cron Worker.
func TestWorkflowSchedules(t *testing.T) {
	cfg, err := AppConfig(App{Name: "app", Modules: []Module{{Name: "index.js", File: "index.js"}}, Workflows: []Workflow{{Binding: "WF", Name: "nightly", ClassName: "Nightly", Schedules: []string{"0 3 * * *"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`(name = "app-schedules", worker`, `(name = "nightly", wrapped = (moduleName = "cloudflare-internal:workflows-api"`} {
		if !strings.Contains(cfg, want) {
			t.Errorf("app config lacks %s", want)
		}
	}
	base := BaseConfig(Base{Bucket: "s3://b", Schedules: map[string]map[string][]string{"app": {"nightly": {"0 3 * * *"}}}})
	for _, want := range []string{`(name = "app-cron", worker`, `(name = "workflow:nightly", service = (name = "app-schedules"`, `\"workflow:nightly\":[\"0 3 * * *\"]`} {
		if !strings.Contains(base, want) {
			t.Errorf("base config lacks %s", want)
		}
	}
	if strings.Contains(base, `\"app\":`) {
		t.Error("an app without crons is called on the Workflow's schedule")
	}
}

// An ai binding runs on the platform's AI gateway with the app's token.
func TestAI(t *testing.T) {
	a, err := appFromConfig("x", map[string]any{"ai": map[string]any{"binding": "AI"}})
	if err != nil {
		t.Fatal(err)
	}
	a.Modules = []Module{{Name: "index.js", File: "index.js"}}
	if _, err := AppConfig(a); err == nil {
		t.Error("ai without the platform's address")
	}
	a.AIURL, a.PlatformToken = "http://homeflare:8788/runtime/ai/x", "tok"
	text, err := AppConfig(a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `(name = "AI", wrapped = (moduleName = "homeflare-internal:ai", innerBindings = [(name = "binding", text = "AI"), (name = "platform", service = "platform"), (name = "url", text = "http://homeflare:8788/runtime/ai/x"), (name = "token", text = "tok")]))`) {
		t.Errorf("binding:\n%s", text)
	}
	if !strings.Contains(BaseConfig(Base{}), `"homeflare-internal:ai"`) {
		t.Error("the base config doesn't carry the ai module")
	}
}

// A browser binding reaches homeflare-browser, naming the app.
func TestBrowser(t *testing.T) {
	a, err := appFromConfig("shop", map[string]any{"browser": map[string]any{"binding": "MYBROWSER"}})
	if err != nil {
		t.Fatal(err)
	}
	a.Modules = []Module{{Name: "index.js", File: "index.js"}}
	text, err := AppConfig(a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `(name = "MYBROWSER", wrapped = (moduleName = "homeflare-internal:browser", innerBindings = [(name = "app", text = "shop"), (name = "service", service = "browser")]))`) {
		t.Errorf("binding:\n%s", text)
	}
	if base := BaseConfig(Base{Browser: "http://homeflare-browser:8080"}); !strings.Contains(base, `(name = "browser", external = (address = "homeflare-browser:8080", http = ()))`) {
		t.Errorf("no browser service in\n%s", base)
	}
}

// An images binding is workerd's own module over the media service.
func TestImages(t *testing.T) {
	a, err := appFromConfig("x", map[string]any{"images": map[string]any{"binding": "IMAGES"}})
	if err != nil {
		t.Fatal(err)
	}
	a.Modules = []Module{{Name: "index.js", File: "index.js"}}
	text, err := AppConfig(a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `(name = "IMAGES", wrapped = (moduleName = "cloudflare-internal:images-api", innerBindings = [(name = "fetcher", service = "media")]))`) {
		t.Errorf("binding:\n%s", text)
	}
}
