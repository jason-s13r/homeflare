package pool

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
)

// The workerd configs of a pool, as Cap'n Proto text:
//
//   - base.capnp, each instance's own config: the pool's storage (workerd's
//     bundled D1, KV and R2 Workers), Homeflare's router, tail and admin
//     Workers, the disk for Durable Objects, and the cluster.
//   - <app>.capnp, an app's deployment: only services (its Worker and its
//     assets), published to the pool's bucket with `workerd deploy`. Its
//     bindings name the base config's services, so every app of the pool
//     reaches the same databases, namespaces and buckets.

// Ports inside an instance.
const (
	HTTPPort    = 8080 // apps, through the router (Caddy sends X-Homeflare-App)
	AdminPort   = 8081 // the platform's D1/KV/R2 console (pool network only)
	ClusterPort = 7000 // peers, and GET /ready
)

// AppHeader names the app a request is for; Caddy sets it, the router reads it.
const AppHeader = "X-Homeflare-App"

// str is s as a Cap'n Proto text literal. Bytes outside printable ASCII
// other than UTF-8 pass as they are (Cap'n Proto text is UTF-8).
func str(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Route is one app the router serves.
type Route struct {
	App string
	// Assets: requests go to the app's assets service, which sends what isn't
	// a file to the Worker, as Cloudflare does.
	Assets bool
}

// Base is what base.capnp needs.
type Base struct {
	Bucket string // s3://<bucket>
	Routes []Route
	// Telemetry is where the tail Worker posts the apps' events
	// (<url>/<app>), and Tokens each app's token for it. Empty: no telemetry.
	Telemetry string
	Tokens    map[string]string
	// Edge is Caddy, for requests the apps make to Homeflare's own hostnames
	// (Hosts); everything else goes to the public Internet only.
	Edge  string
	Hosts []string
	// KV and R2 are the pool's namespace ids and bucket names, which the
	// admin Worker binds for the Dashboard's KV editor and R2 browser.
	KV, R2 []string
	// Usage is where the meter sink posts the pool's counts, with
	// UsageToken. Empty: counts stay in the instance.
	Usage, UsageToken string
	// Door is the key the admin Worker sends to the apps' doors (App.Door).
	Door string
	// EmailRelay is Homeflare's email relay (http://host:port), for
	// send_email bindings; empty: none.
	EmailRelay string
	// Media is Homeflare's media service (http://host:port), for media
	// bindings; empty: none.
	Media string
	// Browser is Homeflare's browser service (http://host:port), for
	// browser bindings.
	Browser string
	// Consumers are the pool's queues' consumers, by queue.
	Consumers map[string]PoolConsumer
	// Crons are each app's cron expressions. workerd arms the cron Workers
	// of the base config only, so each app's is here, calling the app.
	Crons map[string][]string
	// Schedules are each app's Workflow schedules: Workflow name to cron
	// expressions. The app's cron Worker starts an instance through the
	// app's schedule bridge (<app>-schedules).
	Schedules map[string]map[string][]string
}

// BaseConfig is base.capnp: identical on every instance of the pool.
func BaseConfig(b Base) string {
	routes := append([]Route(nil), b.Routes...)
	sort.Slice(routes, func(i, j int) bool { return routes[i].App < routes[j].App })
	table := map[string]string{}
	var routerBindings []string
	for i, r := range routes {
		binding := fmt.Sprintf("APP_%d", i)
		table[r.App] = binding
		target := r.App
		if r.Assets {
			target = r.App + "-assets"
		}
		routerBindings = append(routerBindings, fmt.Sprintf("(name = %s, service = %s)", str(binding), str(target)))
	}
	routerBindings = append(routerBindings, fmt.Sprintf("(name = \"ROUTES\", json = %s)", str(jsonText(table))))
	// The admin Worker reaches each app's Worker itself (never its assets),
	// for the door to its Durable Objects.
	apps := map[string]string{}
	var adminApps []string
	for i, r := range routes {
		binding := fmt.Sprintf("WORKER_%d", i)
		apps[r.App] = binding
		adminApps = append(adminApps, fmt.Sprintf("        (name = %s, service = %s),\n", str(binding), str(r.App)))
	}

	tailBindings := []string{fmt.Sprintf("(name = \"URL\", text = %s)", str(b.Telemetry))}
	tokens := b.Tokens
	if tokens == nil {
		tokens = map[string]string{}
	}
	tailBindings = append(tailBindings, fmt.Sprintf("(name = \"TOKENS\", json = %s)", str(jsonText(tokens))))
	if b.Telemetry != "" {
		tailBindings = append(tailBindings, `(name = "PLATFORM", service = "platform")`)
	}

	hosts := append([]string(nil), b.Hosts...)
	sort.Strings(hosts)
	egressBindings := []string{
		fmt.Sprintf("(name = \"HOSTS\", json = %s)", str(jsonText(hosts))),
		`(name = "PUBLIC", service = "public-internet")`,
	}
	if b.Edge != "" {
		egressBindings = append(egressBindings, `(name = "EDGE", service = "edge")`)
	}

	var s strings.Builder
	s.WriteString("# Written by the Homeflare platform; changes are overwritten.\n")
	s.WriteString("using Workerd = import \"/workerd/workerd.capnp\";\n\n")
	s.WriteString("const config :Workerd.Config = (\n  services = [\n")
	w := func(f string, a ...any) { fmt.Fprintf(&s, f, a...) }
	w("    (name = \"router\", worker = (\n")
	w("      modules = [(name = \"router.js\", esModule = embed \"router.js\")],\n")
	w("      compatibilityDate = \"2026-01-01\",\n")
	w("      bindings = [%s])),\n", strings.Join(append(routerBindings, `(name = "SINK", service = "meter-sink")`), ", "))
	sinkBindings := []string{}
	if b.Usage != "" && b.Telemetry != "" {
		sinkBindings = append(sinkBindings, `(name = "PLATFORM", service = "platform")`,
			fmt.Sprintf("(name = \"URL\", text = %s)", str(b.Usage)), fmt.Sprintf("(name = \"TOKEN\", text = %s)", str(b.UsageToken)))
	}
	w("    (name = \"meter-sink\", worker = (\n")
	w("      modules = [(name = \"sink.js\", esModule = embed \"sink.js\")],\n")
	w("      compatibilityDate = \"2026-01-01\",\n")
	w("      bindings = [%s])),\n", strings.Join(sinkBindings, ", "))
	w("    (name = \"tail\", worker = (\n")
	w("      modules = [(name = \"tail.js\", esModule = embed \"tail.js\")],\n")
	w("      compatibilityDate = \"2026-01-01\",\n")
	w("      bindings = [%s])),\n", strings.Join(tailBindings, ", "))
	w("    (name = \"egress\", worker = (\n")
	w("      modules = [(name = \"egress.js\", esModule = embed \"egress.js\")],\n")
	w("      compatibilityDate = \"2026-01-01\",\n")
	w("      globalOutbound = \"public-internet\",\n")
	w("      bindings = [%s])),\n", strings.Join(egressBindings, ", "))
	w("    (name = \"public-internet\", network = (allow = [\"public\"], tlsOptions = (trustBrowserCas = true))),\n")
	if b.Edge != "" {
		w("    (name = \"edge\", external = (address = %s, http = ())),\n", str(b.Edge))
	}
	if b.Telemetry != "" {
		w("    (name = \"platform\", external = (address = %s, http = ())),\n", str(hostPort(b.Telemetry)))
	}
	if b.Media != "" {
		w("    (name = \"media\", external = (address = %s, http = ())),\n", str(hostPort(b.Media)))
	}
	if b.Browser != "" {
		w("    (name = \"browser\", external = (address = %s, http = ())),\n", str(hostPort(b.Browser)))
	}
	if b.EmailRelay != "" {
		w("    (name = \"email-relay\", external = (address = %s, http = ())),\n", str(hostPort(b.EmailRelay)))
	}
	w("    (name = \"admin\", worker = (\n")
	w("      modules = [(name = \"admin.js\", esModule = embed \"admin.js\")],\n")
	w("      compatibilityDate = \"2026-01-01\",\n")
	w("      bindings = [\n")
	w("        (name = \"D1\", durableObjectNamespace = (serviceName = \"d1\", className = \"D1Database\")),\n")
	stores := map[string]map[string]string{"kv": {}, "r2": {}}
	for i, id := range sorted(b.KV) {
		name := fmt.Sprintf("KV_%d", i)
		stores["kv"][id] = name
		w("        (name = %s, kvNamespace = (name = \"kv\", props = (json = %s))),\n", str(name), str(jsonText(map[string]string{"namespace": id})))
	}
	for i, bucket := range sorted(b.R2) {
		name := fmt.Sprintf("R2_%d", i)
		stores["r2"][bucket] = name
		w("        (name = %s, r2Bucket = (name = \"r2\", props = (json = %s))),\n", str(name), str(jsonText(map[string]string{"bucket": bucket})))
	}
	for _, line := range adminApps {
		s.WriteString(line)
	}
	w("        (name = \"APPS\", json = %s),\n", str(jsonText(apps)))
	w("        (name = \"DOOR\", text = %s),\n", str(b.Door))
	w("        (name = \"SINK\", service = \"meter-sink\"),\n")
	w("        (name = \"STORES\", json = %s)])),\n", str(jsonText(stores)))
	w("    (name = \"d1\", worker = (\n")
	w("      modules = [(name = \"d1.js\", bundled = \"/workerd/d1.js\")],\n")
	w("      compatibilityDate = \"2026-01-01\",\n")
	w("      durableObjectNamespaces = [(className = \"D1Database\", uniqueKey = \"hf-d1\", enableSql = true)],\n")
	w("      durableObjectStorage = (localDisk = \"do-storage\"),\n")
	w("      bindings = [(name = \"DATABASE\", durableObjectNamespace = \"D1Database\")])),\n")
	w("    (name = \"kv\", worker = (\n")
	w("      modules = [(name = \"kv.js\", bundled = \"/workerd/kv.js\")],\n")
	w("      compatibilityDate = \"2026-01-01\",\n")
	w("      durableObjectNamespaces = [(className = \"KVNamespace\", uniqueKey = \"hf-kv\", enableSql = true)],\n")
	w("      durableObjectStorage = (localDisk = \"do-storage\"),\n")
	w("      bindings = [\n")
	w("        (name = \"SHARD\", durableObjectNamespace = \"KVNamespace\"),\n")
	w("        (name = \"BLOBS\", service = \"kv-blobs\"),\n")
	w("        (name = \"BLOB_CACHE\", service = \"kv-blob-cache\"),\n")
	w("        (name = \"CLUSTERED\", json = \"true\")])),\n")
	w("    (name = \"kv-blobs\", bucket = (path = \"kv\")),\n")
	w("    (name = \"kv-blob-cache\", disk = (path = \"/data/kv-cache\", writable = true)),\n")
	w("    (name = \"r2\", worker = (\n")
	w("      modules = [(name = \"r2.js\", bundled = \"/workerd/r2.js\")],\n")
	w("      compatibilityDate = \"2026-01-01\",\n")
	w("      bindings = [(name = \"BLOBS\", service = \"r2-blobs\")])),\n")
	w("    (name = \"r2-blobs\", bucket = (path = \"r2\")),\n")
	w("    (name = \"do-storage\", disk = (path = \"/data/do\", writable = true)),\n")
	// The pool's queues: shards are Durable Objects, so messages fail over
	// with the instances; each consumer is a binding to its app.
	consumers := map[string]map[string]any{}
	var queueBindings []string
	consumerApps := map[string]string{}
	for _, q := range sortedKeys(b.Consumers) {
		c := b.Consumers[q]
		binding, ok := consumerApps[c.App]
		if !ok {
			binding = fmt.Sprintf("CONSUMER_%d", len(consumerApps))
			consumerApps[c.App] = binding
			queueBindings = append(queueBindings, fmt.Sprintf("        (name = %s, service = %s),\n", str(binding), str(c.App)))
		}
		entry := map[string]any{"consumer": binding}
		for k, v := range c.Settings {
			entry[k] = v
		}
		consumers[q] = entry
	}
	w("    (name = \"queues\", worker = (\n")
	w("      modules = [(name = \"queues.js\", bundled = \"/workerd/queues.js\")],\n")
	w("      compatibilityDate = \"2026-01-01\",\n")
	w("      compatibilityFlags = [\"service_binding_extra_handlers\"],\n")
	w("      durableObjectNamespaces = [(className = \"QueueShard\", uniqueKey = \"hf-queues\", enableSql = true)],\n")
	w("      durableObjectStorage = (localDisk = \"do-storage\"),\n")
	w("      bindings = [\n")
	w("        (name = \"SHARD\", durableObjectNamespace = \"QueueShard\"),\n")
	for _, l := range queueBindings {
		s.WriteString(l)
	}
	w("        (name = \"CLUSTERED\", json = \"true\"),\n")
	w("        (name = \"CONSUMERS\", json = %s)])),\n", str(jsonText(consumers)))
	// Each schedule is a Durable Object whose alarm runs it, so an
	// occurrence runs once in the cluster, however many instances.
	timed := map[string]bool{}
	for app, c := range b.Crons {
		timed[app] = timed[app] || len(c) > 0
	}
	for app, sc := range b.Schedules {
		timed[app] = timed[app] || len(sc) > 0
	}
	for _, app := range sortedKeys(timed) {
		if !timed[app] {
			continue
		}
		crons := map[string][]string{}
		if len(b.Crons[app]) > 0 {
			crons["app"] = b.Crons[app]
		}
		var extra []string
		for _, wf := range sortedKeys(b.Schedules[app]) {
			crons["workflow:"+wf] = b.Schedules[app][wf]
			extra = append(extra, fmt.Sprintf("        (name = %s, service = (name = %s, props = (json = %s))),\n",
				str("workflow:"+wf), str(app+"-schedules"), str(jsonText(map[string]string{"workflow": wf}))))
		}
		w("    (name = %s, worker = (\n", str(app+"-cron"))
		w("      modules = [(name = \"cron.js\", bundled = \"/workerd/cron.js\")],\n")
		w("      compatibilityDate = \"2026-01-01\",\n")
		w("      compatibilityFlags = [\"service_binding_extra_handlers\"],\n")
		w("      durableObjectNamespaces = [(className = \"Schedule\", uniqueKey = %s, enableSql = true)],\n", str(UniqueKey(app, "cron-Schedule")))
		w("      durableObjectStorage = (localDisk = \"do-storage\"),\n")
		w("      bindings = [\n")
		w("        (name = \"SCHEDULE\", durableObjectNamespace = \"Schedule\"),\n")
		w("        (name = \"CRONS\", json = %s),\n", str(jsonText(crons)))
		for _, l := range extra {
			s.WriteString(l)
		}
		w("        (name = \"app\", service = %s)])),\n", str(app))
	}
	// The apps' Cache API (caches.default, caches.open): one cache the
	// instances share, an entry on one of them.
	w("    (name = \"cache\", cache = (path = \"/data/cache\")),\n")
	s.WriteString("  ],\n")
	w("  sockets = [\n")
	w("    (name = \"http\", address = \"*:%d\", http = (), service = \"router\"),\n", HTTPPort)
	w("    (name = \"admin\", address = \"*:%d\", http = (), service = \"admin\"),\n", AdminPort)
	w("  ],\n")
	w("  cluster = (bucket = %s, address = \"0.0.0.0:%d\"),\n", str(b.Bucket), ClusterPort)
	// Bindings that wrap these modules: Email Sending, Media, Secrets Store,
	// Workers AI and Browser Rendering.
	w("  extensions = [(modules = [(name = %s, internal = true, esModule = %s), (name = %s, internal = true, esModule = %s), (name = %s, internal = true, esModule = %s), (name = %s, internal = true, esModule = %s), (name = %s, internal = true, esModule = %s)])],\n",
		str(sendEmailModule), str(sendEmailJS), str(mediaModule), str(mediaJS), str(secretsStoreModule), str(secretsStoreJS), str(aiModule), str(aiJS), str(browserModule), str(browserJS))
	s.WriteString(");\n")
	return s.String()
}

// hostPort is the host:port of an http:// URL.
func hostPort(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "http://"), "https://")
	if i := strings.IndexByte(u, '/'); i >= 0 {
		u = u[:i]
	}
	if !strings.Contains(u, ":") {
		u += ":80"
	}
	return u
}

// Module is one module of an app's Worker, a file beside its .capnp.
type Module struct {
	Name string // as imported, e.g. index.js
	File string // relative to the .capnp
	Kind string // esModule, wasm, text, data, json
}

// App is what an app's deployment needs.
type App struct {
	Name               string
	Modules            []Module // the first is the main module
	CompatibilityDate  string
	CompatibilityFlags []string
	// Vars are text (strings) or JSON (anything else); secrets are text.
	Vars    map[string]any
	Secrets map[string]string
	D1      []Binding // Binding.ID: the database id
	KV      []Binding // the namespace id
	R2      []Binding // the bucket name
	DOs     []DOBinding
	Classes []DOClass // the Durable Object classes the app exports
	// CelldIDs: the app was converted from celld, and its classes keep
	// celld's namespace keys, so every object keeps its celld ID.
	CelldIDs bool
	// Assets is the directory the instances see (/pool/...), and AssetsConfig
	// Wrangler's assets settings; AssetsBinding is the Worker's binding to them.
	Assets        string
	AssetsConfig  map[string]any
	AssetsBinding string
	// Services are service bindings to Workers of the same pool (or the
	// app itself); RateLimits the app's rate limits; Crons its cron
	// triggers' expressions, which the base config runs (CronsFile).
	Services   []ServiceBinding
	RateLimits []RateLimit
	Crons      []string
	// Producers are queue bindings (Binding.ID: the queue), to the pool's
	// queues service; Consumers the queues the app consumes, which the base
	// config delivers (queuesFile).
	Producers []Binding
	Consumers []QueueConsumer
	// Workflows are the app's Workflow bindings: its own Workflows (Script
	// empty or the app), which its engine runs, or another pool Worker's.
	Workflows []Workflow
	// Loaders are Worker Loader bindings.
	Loaders []string
	// SecretsStore are Secrets Store bindings, read through the platform
	// at SecretsURL/<store>/<name> with PlatformToken.
	SecretsStore              []SecretRef
	SecretsURL, PlatformToken string
	// AI is the ai binding's name, run by the platform's AI gateway at
	// AIURL with PlatformToken.
	AI, AIURL string
	// Browser is the browser binding's name, run by the browser service.
	Browser string
	// Images is the images binding's name: workerd's own binding module,
	// answered by the media service.
	Images string
	// Containers are the Durable Object classes with a container, by
	// class name; Engine is the pool's container engine socket and session
	// (see the pool engine) when any is set.
	Containers map[string]ContainerClass
	Engine     Engine
	// Emails are send_email bindings (Config: the binding's address
	// settings), through EmailURL with EmailToken, the app's place on
	// Homeflare's email relay.
	// Media are media bindings, done by the pool's media service.
	Media                []string
	Emails               []EmailBinding
	EmailURL, EmailToken string
	// Door, when set, puts doorJS in front of the app's main module: the
	// admin Worker's way to import and export the app's Durable Objects.
	Door string
}

type Binding struct{ Name, ID string }

// ServiceBinding binds a Worker of the pool (Service), at an entrypoint.
type ServiceBinding struct{ Name, Service, Entrypoint string }

// Workflow is a Workflow binding. Workflow names are the pool's, as an
// account's are on Cloudflare: workerd keys each one's instances by name.
type Workflow struct {
	Binding, Name, ClassName, Script string
	Settings                         map[string]any // steps, retention
	// Schedules are cron expressions that each start an instance (an own
	// Workflow's only).
	Schedules []string
}

// own is whether the Workflow is the app's (its engine runs it).
func (w Workflow) own(app string) bool { return w.Script == "" || w.Script == app }

// ContainerClass is a Durable Object class's container: its image and
// instance type, and whether it runs a nested engine (Privileged; still not
// --privileged: the pool engine gives it a narrower set).
type ContainerClass struct {
	Image        string `json:"image"`
	InstanceType string `json:"instance_type"`
	Privileged   bool   `json:"privileged"`
}

// Engine is how an instance's workerd reaches its container engine: the
// pool engine's socket, the session that prefixes its container names, and
// the egress sidecar's image.
type Engine struct{ Socket, Session, Sidecar string }

// empty reports whether e names no engine.
func (e Engine) empty() bool { return e.Socket == "" }

// EmailBinding is a send_email binding and its address settings.
type EmailBinding struct {
	Name   string
	Config map[string]any
}

// QueueConsumer is a queue the app's queue() handler consumes, with the
// queues Worker's settings (maxBatchSize and so on).
type QueueConsumer struct {
	Queue    string         `json:"queue"`
	Settings map[string]any `json:"settings,omitempty"`
}

// PoolConsumer is a queue's consumer, for the base config.
type PoolConsumer struct {
	App      string
	Settings map[string]any
}

// RateLimit is a rate limit binding: Namespace's counts, Limit calls per
// Period seconds (10 or 60).
type RateLimit struct {
	Name, Namespace string
	Limit, Period   int
}

// DOBinding binds a class of this app, or (Script) of another app of the pool.
type DOBinding struct{ Name, Class, Script string }

// DOClass is a class with its storage key: the name its objects are kept
// under, which a rename keeps.
type DOClass struct {
	Name, Key string
	SQL       bool
}

// UniqueKey is a class's namespace key in the pool: one per app and class.
func UniqueKey(app, key string) string { return app + "-" + key }

// CelldKey is celld's namespace key for a Worker's class (celld's
// engine_api.rs namespace_key): workerd derives IDs from it exactly as celld
// does, so objects keep their celld IDs.
func CelldKey(app, class string) string {
	return fmt.Sprintf("cells:v1:%d:%s:%s", len(app), app, class)
}

// ClassKey is the uniqueKey of one of the app's classes.
func (a App) ClassKey(c DOClass) string {
	if a.CelldIDs {
		return CelldKey(a.Name, c.Name)
	}
	return UniqueKey(a.Name, c.Key)
}

// AppConfig is <app>.capnp, holding the constant `app`.
func AppConfig(a App) (string, error) {
	if len(a.Modules) == 0 {
		return "", fmt.Errorf("no modules")
	}
	var bindings []string
	add := func(f string, args ...any) { bindings = append(bindings, fmt.Sprintf(f, args...)) }
	for _, k := range sortedKeys(a.Vars) {
		switch v := a.Vars[k].(type) {
		case string:
			add("(name = %s, text = %s)", str(k), str(v))
		default:
			add("(name = %s, json = %s)", str(k), str(jsonText(v)))
		}
	}
	for _, k := range sortedKeys(a.Secrets) {
		add("(name = %s, text = %s)", str(k), str(a.Secrets[k]))
	}
	// Each storage binding goes through a meter of its own (see meterJS),
	// which forwards to the storage Worker with the binding's props.
	var meters []string
	meter := func(kind, target, propKey, id string) string {
		name := fmt.Sprintf("%s-meter-%d", a.Name, len(meters))
		meters = append(meters, fmt.Sprintf(`    (name = %s, worker = (
      modules = [(name = "meter.js", esModule = %s)],
      compatibilityDate = "2026-01-01",
      globalOutbound = "egress",
      bindings = [
        (name = "TARGET", service = (name = %s, props = (json = %s))),
        (name = "SINK", service = "meter-sink"),
        (name = "METER", json = %s)])),
`, str(name), str(meterJS), str(target), str(jsonText(map[string]string{propKey: id})),
			str(jsonText(map[string]string{"app": a.Name, "kind": kind, "id": id}))))
		return name
	}
	for _, d := range a.D1 {
		add(`(name = %s, wrapped = (moduleName = "cloudflare-internal:d1-api", innerBindings = [(name = "fetcher", service = %s)]))`,
			str(d.Name), str(meter("d1", "d1", "database", d.ID)))
	}
	for _, k := range a.KV {
		add(`(name = %s, kvNamespace = %s)`, str(k.Name), str(meter("kv", "kv", "namespace", k.ID)))
	}
	for _, r := range a.R2 {
		add(`(name = %s, r2Bucket = %s)`, str(r.Name), str(meter("r2", "r2", "bucket", r.ID)))
	}
	for _, d := range a.DOs {
		if d.Script == "" || d.Script == a.Name {
			add("(name = %s, durableObjectNamespace = %s)", str(d.Name), str(d.Class))
		} else {
			add("(name = %s, durableObjectNamespace = (serviceName = %s, className = %s))", str(d.Name), str(d.Script), str(d.Class))
		}
	}
	if a.Assets != "" && a.AssetsBinding != "" {
		add(`(name = %s, service = (name = %s, entrypoint = "AssetWorker"))`, str(a.AssetsBinding), str(a.Name+"-assets"))
	}
	for _, sb := range a.Services {
		if sb.Entrypoint != "" {
			add("(name = %s, service = (name = %s, entrypoint = %s))", str(sb.Name), str(sb.Service), str(sb.Entrypoint))
		} else {
			add("(name = %s, service = %s)", str(sb.Name), str(sb.Service))
		}
	}
	for _, wf := range a.Workflows {
		script := a.Name
		if !wf.own(a.Name) {
			script = wf.Script
		}
		add(`(name = %s, wrapped = (moduleName = "cloudflare-internal:workflows-api", innerBindings = [(name = "fetcher", service = (name = %s, entrypoint = "WorkflowBinding", props = (json = %s)))]))`,
			str(wf.Binding), str(script+"-workflows"), str(jsonText(map[string]string{"workflow": wf.Name})))
	}
	if len(a.Emails) > 0 && a.EmailURL == "" {
		return "", fmt.Errorf("send_email needs Homeflare's email relay (HOMEFLARE_EMAIL=cloudflare)")
	}
	for _, e := range a.Emails {
		cfg := e.Config
		if cfg == nil {
			cfg = map[string]any{}
		}
		add(`(name = %s, wrapped = (moduleName = %s, innerBindings = [(name = "binding", text = %s), (name = "config", json = %s), (name = "relay", service = "email-relay"), (name = "url", text = %s), (name = "token", text = %s)]))`,
			str(e.Name), str(sendEmailModule), str(e.Name), str(jsonText(cfg)), str(a.EmailURL), str(a.EmailToken))
	}
	if len(a.SecretsStore) > 0 && a.SecretsURL == "" {
		return "", fmt.Errorf("secrets_store_secrets need the platform's address (telemetry on)")
	}
	for _, sr := range a.SecretsStore {
		add(`(name = %s, wrapped = (moduleName = %s, innerBindings = [(name = "binding", text = %s), (name = "platform", service = "platform"), (name = "url", text = %s), (name = "token", text = %s)]))`,
			str(sr.Binding), str(secretsStoreModule), str(sr.Binding),
			str(a.SecretsURL+"/"+url.PathEscape(sr.StoreID)+"/"+url.PathEscape(sr.Name)), str(a.PlatformToken))
	}
	if a.Images != "" {
		add(`(name = %s, wrapped = (moduleName = "cloudflare-internal:images-api", innerBindings = [(name = "fetcher", service = "media")]))`, str(a.Images))
	}
	if a.Browser != "" {
		add(`(name = %s, wrapped = (moduleName = %s, innerBindings = [(name = "app", text = %s), (name = "service", service = "browser")]))`,
			str(a.Browser), str(browserModule), str(a.Name))
	}
	if a.AI != "" {
		if a.AIURL == "" {
			return "", fmt.Errorf("ai needs the platform's address (telemetry on)")
		}
		add(`(name = %s, wrapped = (moduleName = %s, innerBindings = [(name = "binding", text = %s), (name = "platform", service = "platform"), (name = "url", text = %s), (name = "token", text = %s)]))`,
			str(a.AI), str(aiModule), str(a.AI), str(a.AIURL), str(a.PlatformToken))
	}
	for _, m := range a.Media {
		add(`(name = %s, wrapped = (moduleName = %s, innerBindings = [(name = "binding", text = %s), (name = "service", service = "media")]))`,
			str(m), str(mediaModule), str(m))
	}
	for _, l := range a.Loaders {
		add("(name = %s, workerLoader = ())", str(l))
	}
	for _, q := range a.Producers {
		add("(name = %s, queue = (name = \"queues\", props = (json = %s)))", str(q.Name), str(jsonText(map[string]string{"queue": q.ID})))
	}
	for _, rl := range a.RateLimits {
		add(`(name = %s, service = (name = %s, entrypoint = "RateLimit", props = (json = %s)))`, str(rl.Name), str(a.Name+"-ratelimit"),
			str(jsonText(map[string]any{"namespace": rl.Namespace, "limit": rl.Limit, "period": rl.Period})))
	}
	door := a.Door != "" && (a.Modules[0].Kind == "" || a.Modules[0].Kind == "esModule")
	if door {
		for _, c := range a.Classes {
			if !jsIdent.MatchString(c.Name) {
				return "", fmt.Errorf("durable object class %q isn't a JavaScript name", c.Name)
			}
			add("(name = %s, durableObjectNamespace = %s)", str(doorBinding+c.Name), str(c.Name))
		}
		add("(name = %s, text = %s)", str(doorBinding), str(a.Door))
	}

	var s strings.Builder
	w := func(f string, args ...any) { fmt.Fprintf(&s, f, args...) }
	s.WriteString("# Written by the Homeflare platform.\n")
	s.WriteString("using Workerd = import \"/workerd/workerd.capnp\";\n\n")
	s.WriteString("const app :Workerd.Config = (services = [\n")
	w("  (name = %s, worker = (\n", str(a.Name))
	var mods []string
	if door {
		mods = append(mods, fmt.Sprintf("(name = %s, esModule = %s)", str(doorModule), str(DoorModule(a.Modules[0].Name, a.Classes))),
			// The pool's door.js, from apps/<app>/<version>/.
			fmt.Sprintf("(name = %s, esModule = embed %s)", str(doorLib), str("../../../"+doorLibFile)))
	}
	for _, m := range a.Modules {
		kind := m.Kind
		if kind == "" {
			kind = "esModule"
		}
		mods = append(mods, fmt.Sprintf("(name = %s, %s = embed %s)", str(m.Name), kind, str(m.File)))
	}
	w("    modules = [%s],\n", strings.Join(mods, ", "))
	w("    compatibilityDate = %s,\n", str(a.CompatibilityDate))
	if len(a.CompatibilityFlags) > 0 {
		var flags []string
		for _, f := range a.CompatibilityFlags {
			flags = append(flags, str(f))
		}
		w("    compatibilityFlags = [%s],\n", strings.Join(flags, ", "))
	}
	w("    bindings = [\n      %s],\n", strings.Join(bindings, ",\n      "))
	if len(a.Classes) > 0 {
		var ns []string
		for _, c := range a.Classes {
			cont := ""
			if cc, ok := a.Containers[c.Name]; ok && cc.Image != "" {
				cont = fmt.Sprintf(", container = (imageName = %s)", str(cc.Image))
			}
			ns = append(ns, fmt.Sprintf("(className = %s, uniqueKey = %s, enableSql = %t%s)", str(c.Name), str(a.ClassKey(c)), c.SQL, cont))
		}
		w("    durableObjectNamespaces = [%s],\n", strings.Join(ns, ", "))
		w("    durableObjectStorage = (localDisk = \"do-storage\"),\n")
	}
	var own []Workflow
	for _, wf := range a.Workflows {
		if wf.own(a.Name) {
			own = append(own, wf)
		}
	}
	if len(own) > 0 {
		var list []string
		for _, wf := range own {
			list = append(list, fmt.Sprintf(`(className = %s, name = %s, bindingService = (name = %s, entrypoint = "WorkflowBinding", props = (json = %s)))`,
				str(wf.ClassName), str(wf.Name), str(a.Name+"-workflows"), str(jsonText(map[string]string{"workflow": wf.Name}))))
		}
		w("    workflowsEngine = (actorClass = (name = %s, entrypoint = \"Engine\"), workflows = [%s]),\n", str(a.Name+"-workflows"), strings.Join(list, ", "))
	}
	if len(a.Containers) > 0 {
		if a.Engine.empty() {
			return "", fmt.Errorf("containers need HOMEFLARE_CONTAINERS=on, which gives pools a container engine")
		}
		w("    containerEngine = (localDocker = (socketPath = %s, containerEgressInterceptorImage = %s, sessionId = %s)),\n",
			str("unix:"+a.Engine.Socket), str(a.Engine.Sidecar), str(a.Engine.Session))
	}
	w("    globalOutbound = \"egress\",\n")
	w("    cacheApiOutbound = \"cache\",\n")
	// The tail Worker learns which app an event is from its props.
	w("    tails = [(name = \"tail\", props = (json = %s))])),\n", str(jsonText(map[string]string{"app": a.Name})))
	if a.Assets != "" {
		cfg := a.AssetsConfig
		if cfg == nil {
			cfg = map[string]any{}
		}
		w("  (name = %s, assets = (path = %s, config = %s, userWorker = %s)),\n",
			str(a.Name+"-assets"), str(a.Assets), str(jsonText(cfg)), str(a.Name))
	}
	for _, m := range meters {
		s.WriteString(m)
	}
	if len(own) > 0 {
		// The engine: each Workflow's instances are Durable Objects, keyed
		// by its name, in the cluster's storage.
		settings := map[string]any{}
		var bs []string
		for _, wf := range own {
			cfg := wf.Settings
			if cfg == nil {
				cfg = map[string]any{}
			}
			settings[wf.Name] = cfg
			bs = append(bs, fmt.Sprintf("      (name = %s, durableObjectNamespace = (className = %s, serviceName = %s)),\n",
				str("workflow:"+wf.Name), str("miniflare-workflows-"+wf.Name), str(a.Name)))
		}
		w("  (name = %s, worker = (\n", str(a.Name+"-workflows"))
		w("    modules = [(name = \"workflows.js\", bundled = \"/workerd/workflows.js\")],\n")
		w("    compatibilityDate = \"2026-01-01\",\n")
		if preserveNonRetryable(a) {
			w("    compatibilityFlags = [\"workflows_preserve_non_retryable_error_message\"],\n")
		}
		w("    durableObjectStorage = (localDisk = \"do-storage\"),\n")
		w("    bindings = [\n")
		for _, l := range bs {
			s.WriteString(l)
		}
		w("      (name = \"WORKFLOWS\", json = %s)])),\n", str(jsonText(settings)))
	}
	// The schedule bridge: the app's cron Worker calls its scheduled() with
	// the Workflow named in props, which starts an instance. Every own
	// Workflow is bound, as schedules can come apart from the config
	// (Wrangler sends them with the Workflow, after the Worker).
	var scheduled []Workflow
	for _, wf := range a.Workflows {
		if wf.own(a.Name) {
			scheduled = append(scheduled, wf)
		}
	}
	if len(scheduled) > 0 {
		w("  (name = %s, worker = (\n", str(a.Name+"-schedules"))
		w("    modules = [(name = \"schedules.js\", esModule = %s)],\n", str(schedulesJS))
		w("    compatibilityDate = \"2026-01-01\",\n")
		w("    bindings = [\n")
		var bl []string
		for _, wf := range scheduled {
			bl = append(bl, fmt.Sprintf(`      (name = %s, wrapped = (moduleName = "cloudflare-internal:workflows-api", innerBindings = [(name = "fetcher", service = (name = %s, entrypoint = "WorkflowBinding", props = (json = %s)))]))`,
				str(wf.Name), str(a.Name+"-workflows"), str(jsonText(map[string]string{"workflow": wf.Name}))))
		}
		w("%s])),\n", strings.Join(bl, ",\n"))
	}
	if len(a.RateLimits) > 0 {
		// Counts are in each instance's memory: a limit holds per instance.
		w("  (name = %s, worker = (\n", str(a.Name+"-ratelimit"))
		w("    modules = [(name = \"ratelimit.js\", bundled = \"/workerd/ratelimit.js\")],\n")
		w("    compatibilityDate = \"2026-01-01\")),\n")
	}
	s.WriteString("]);\n")
	return s.String(), nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sorted(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return slices.Compact(out)
}

// preserveNonRetryable is whether the engine reports a step's
// NonRetryableError as the app's compatibility settings ask, as
// workerd's wrangler conversion decides.
func preserveNonRetryable(a App) bool {
	has := func(f string) bool { return slices.Contains(a.CompatibilityFlags, f) }
	return has("workflows_preserve_non_retryable_error_message") ||
		(a.CompatibilityDate >= "2026-05-14" && !has("workflows_replace_non_retryable_error_message"))
}

// schedulesJS starts a Workflow's instance for each of its schedules'
// occurrences. The instance's params say which: { scheduledTime, cron }.
const schedulesJS = `// Written by the Homeflare platform.
import { WorkerEntrypoint } from "cloudflare:workers";
export default class extends WorkerEntrypoint {
  async scheduled(controller) {
    const workflow = this.env[this.ctx.props.workflow];
    await workflow.create({ params: { scheduledTime: controller.scheduledTime, cron: controller.cron } });
  }
}
`
