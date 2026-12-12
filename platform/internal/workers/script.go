package workers

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/secrets"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Metadata is the "metadata" part of a script upload (the subset Homeflare reads).
type Metadata struct {
	MainModule         string           `json:"main_module"`
	BodyPart           string           `json:"body_part"`
	Bindings           []map[string]any `json:"bindings"`
	CompatibilityDate  string           `json:"compatibility_date"`
	CompatibilityFlags []string         `json:"compatibility_flags"`
	Migrations         *Migrations      `json:"migrations"`
	KeepBindings       []string         `json:"keep_bindings"`
	KeepAssets         bool             `json:"keep_assets"`
	// Annotations carry Wrangler's --tag and --message
	// (workers/tag, workers/message).
	Annotations map[string]any `json:"annotations"`
	Assets      *struct {
		JWT    string         `json:"jwt"`
		Config map[string]any `json:"config"`
	} `json:"assets"`
}

// Migrations is the Durable Object migration Wrangler sends when the
// Worker's migration tag is behind its config.
type Migrations struct {
	OldTag string           `json:"old_tag"`
	NewTag string           `json:"new_tag"`
	Steps  []map[string]any `json:"steps"`
}

// Module is one uploaded file (the main module, other modules, source maps).
type Module struct {
	Name    string
	Content []byte
	// Type is the part's Content-Type, which is how Wrangler says what kind
	// of module it is (application/octet-stream for Data, text/plain for
	// Text, application/wasm for CompiledWasm).
	Type string
}

// ruleType is the Wrangler module rule for a non-JavaScript module's
// Content-Type, or "" for JavaScript, source maps and unknown types.
func ruleType(contentType string) string {
	ct, _, _ := strings.Cut(contentType, ";")
	switch strings.TrimSpace(strings.ToLower(ct)) {
	case "text/plain":
		return "Text"
	case "application/octet-stream":
		return "Data"
	case "application/wasm":
		return "CompiledWasm"
	}
	return ""
}

// moduleRules turns the upload's non-JavaScript modules into Wrangler
// `rules` by extension, which is how celld's esbuild picks a loader.
func moduleRules(modules []Module) ([]map[string]any, error) {
	byExt := map[string]string{}
	var order []string
	for _, m := range modules {
		typ := ruleType(m.Type)
		if typ == "" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(m.Name))
		switch ext {
		case "":
			return nil, fmt.Errorf("module %q is %s but has no file extension, which celld needs to load it", m.Name, typ)
		case ".js", ".mjs", ".cjs", ".ts", ".mts", ".cts", ".jsx", ".tsx", ".json", ".map":
			// Code (and source maps) whatever the part says: some clients
			// send every part as application/octet-stream.
			continue
		}
		if prev, ok := byExt[ext]; ok {
			if prev != typ {
				return nil, fmt.Errorf("modules ending in %s are both %s and %s; celld loads by extension, so one extension needs one type", ext, prev, typ)
			}
			continue
		}
		byExt[ext] = typ
		order = append(order, ext)
	}
	var rules []map[string]any
	for _, ext := range order {
		rules = append(rules, map[string]any{"type": byExt[ext], "globs": []string{"**/*" + ext}})
	}
	return rules, nil
}

// Prepared is a project directory built from an upload, plus what to record
// once it deploys.
type Prepared struct {
	Dir string
	// Apply records the upload's bindings, vars, migrations and assets on the
	// app, and marks the D1 databases and R2 buckets it binds as the app's.
	Apply func(st *store.State, a *store.App)
	// Secrets are secret_text bindings in the upload, to store before deploying.
	Secrets map[string]string
	// Vars are the app's variables after this upload (keep_vars applied), to
	// store before deploying.
	Vars map[string]store.Var
}

// Builder turns uploads into projects.
type Builder struct {
	Assets *Assets
	Now    func() time.Time
}

// Prepare writes a Wrangler project for the upload to a new temporary
// directory: the modules, the assets and a wrangler.json built from the
// metadata. prev is the app's current state (zero for a new app); st is read
// to resolve D1 databases and R2 buckets.
//
// An upload with no main_module and assets is an assets-only Worker (what
// Wrangler sends for a config with `assets` and no `main`); its project has
// no main either.
func (b *Builder) Prepare(app string, prev store.App, st store.State, meta Metadata, modules []Module) (*Prepared, error) {
	main := meta.MainModule
	assetsOnly := main == "" && meta.BodyPart == "" && (meta.Assets != nil || meta.KeepAssets)
	if main == "" && !assetsOnly {
		return nil, fmt.Errorf("only ES module Workers are supported (the upload has no main_module)")
	}
	dir, err := os.MkdirTemp("", "homeflare-upload-*")
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(dir)
		}
	}()

	hasMain := false
	for _, m := range modules {
		rel, err := cleanAssetPath(m.Name)
		if err != nil {
			return nil, fmt.Errorf("module: %w", err)
		}
		if strings.HasPrefix(rel, "assets"+string(filepath.Separator)) || rel == "wrangler.json" {
			return nil, fmt.Errorf("module name %q is reserved", m.Name)
		}
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(rel)), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, rel), m.Content, 0o644); err != nil {
			return nil, err
		}
		hasMain = hasMain || m.Name == main
	}
	if !hasMain && !assetsOnly {
		return nil, fmt.Errorf("the upload is missing its main module %q", main)
	}

	cfg := map[string]any{"name": app}
	if main != "" {
		cfg["main"] = main
	}
	if meta.CompatibilityDate != "" {
		cfg["compatibility_date"] = meta.CompatibilityDate
	}
	if len(meta.CompatibilityFlags) > 0 {
		cfg["compatibility_flags"] = meta.CompatibilityFlags
	}

	conv, err := convertBindings(app, prev, st, meta)
	if err != nil {
		return nil, err
	}
	for k, v := range conv.config {
		cfg[k] = v
	}
	rules, err := moduleRules(modules)
	if err != nil {
		return nil, err
	}
	if len(rules) > 0 {
		cfg["rules"] = rules
	}

	// Durable Object migrations: celld needs the whole list each deploy.
	migrations := append([]map[string]any(nil), prev.Migrations...)
	if m := meta.Migrations; m != nil && len(m.Steps) > 0 {
		if cur := prev.MigrationTag(); m.OldTag != cur {
			return nil, fmt.Errorf("Durable Object migrations: the Worker is at tag %q, but the upload migrates from %q", cur, m.OldTag)
		}
		if m.NewTag == "" {
			return nil, fmt.Errorf("Durable Object migrations need a new_tag")
		}
		migrations = append(migrations, mergeSteps(m.NewTag, m.Steps))
	}
	if len(migrations) > 0 {
		cfg["migrations"] = migrations
	}

	// Static assets.
	var assetFiles map[string]string
	assetsConfig := prev.AssetsConfig
	switch {
	case meta.Assets != nil && meta.Assets.JWT != "":
		manifest, err := b.Assets.Manifest(meta.Assets.JWT, app)
		if err != nil {
			return nil, err
		}
		assetFiles = map[string]string{}
		for p, e := range manifest {
			assetFiles[p] = e.Hash
		}
		assetsConfig = meta.Assets.Config
	case meta.KeepAssets || (meta.Assets != nil && meta.Assets.JWT == ""):
		assetFiles = prev.Assets
		if meta.Assets != nil && meta.Assets.Config != nil {
			assetsConfig = meta.Assets.Config
		}
	}
	if assetFiles != nil {
		assetsDir := filepath.Join(dir, "assets")
		if err := os.MkdirAll(assetsDir, 0o755); err != nil {
			return nil, err
		}
		if err := b.Assets.Materialize(assetFiles, assetsDir); err != nil {
			return nil, err
		}
		a := map[string]any{"directory": "assets"}
		if conv.assetsBinding != "" {
			a["binding"] = conv.assetsBinding
		}
		for _, k := range []string{"html_handling", "not_found_handling", "run_worker_first"} {
			if v, ok := assetsConfig[k]; ok && v != nil {
				a[k] = v
			}
		}
		for _, f := range []string{"_redirects", "_headers"} {
			if s, ok := assetsConfig[f].(string); ok && s != "" {
				if err := os.WriteFile(filepath.Join(assetsDir, f), []byte(s), 0o644); err != nil {
					return nil, err
				}
			}
		}
		cfg["assets"] = a
	} else if assetsOnly {
		return nil, fmt.Errorf("the upload has no main_module and no assets to serve")
	}

	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "wrangler.json"), body, 0o644); err != nil {
		return nil, err
	}

	ok = true
	return &Prepared{
		Dir:     dir,
		Secrets: conv.secrets,
		Vars:    conv.vars,
		Apply: func(st *store.State, a *store.App) {
			a.Bindings = conv.bindings
			a.Migrations = migrations
			if assetFiles != nil {
				a.Assets = assetFiles
				a.AssetsConfig = assetsConfig
			}
			now := b.Now()
			for _, db := range conv.newD1 {
				if st.FindD1(db.UUID) == nil {
					db.CreatedOn = now
					st.D1 = append(st.D1, db)
				}
			}
			// In a pool, what the Worker binds is the pool's; otherwise the
			// Worker's.
			owner, pool := app, conv.pool
			if pool != "" {
				owner = ""
			}
			for _, id := range conv.d1 {
				if db := st.FindD1(id); db != nil {
					db.App, db.Pool = owner, pool
				}
			}
			for _, name := range conv.r2 {
				if bk := st.FindR2(name); bk != nil {
					bk.App, bk.Pool = owner, pool
				} else {
					st.R2 = append(st.R2, store.R2Bucket{Name: name, App: owner, Pool: pool, CreatedOn: now})
				}
			}
			for _, id := range conv.kv {
				if ns := st.FindKV(id); ns != nil {
					ns.App, ns.Pool = owner, pool
				} else {
					st.KV = append(st.KV, store.KVNamespace{ID: id, Title: id, App: owner, Pool: pool, CreatedOn: now})
				}
			}
			for _, name := range conv.queues {
				if q := st.FindQueue(name); q != nil {
					q.App = app
				} else {
					st.Queues = append(st.Queues, store.Queue{ID: newQueueID(), Name: name, App: app, CreatedOn: now, ModifiedOn: now})
				}
			}
		},
	}, nil
}

type converted struct {
	config        map[string]any
	bindings      []map[string]any // resolved, as recorded on the app
	vars          map[string]store.Var
	secrets       map[string]string
	assetsBinding string
	d1            []string // database UUIDs
	r2            []string // bucket names
	kv            []string // namespace ids
	queues        []string // queue names
	newD1         []store.D1Database
	// pool is the workerd pool the Worker runs in ("" for its own runtime):
	// its D1, KV and R2 belong to the pool, for any of its Workers to bind.
	pool string
}

// mayBind checks that app (in pool, or "" on its own runtime) may bind a
// resource now held by resApp or resPool. A pool's Workers share its
// resources; a Worker on its own runtime keeps its own. A resource nobody
// holds goes to whoever binds it first; a Worker moving into a pool takes
// its own along.
func mayBind(what, label, app, pool, resApp, resPool string) error {
	switch {
	case pool != "" && (resPool == pool || resPool == "" && (resApp == "" || resApp == app)):
		return nil
	case pool == "" && resPool == "" && (resApp == "" || resApp == app):
		return nil
	case resPool != "" && pool == "":
		return fmt.Errorf("%s %q belongs to the pool %q: move this Worker into it (runtime pool:%s) to bind it", what, label, resPool, resPool)
	case resPool != "":
		return fmt.Errorf("%s %q belongs to the pool %q, not this Worker's pool %q", what, label, resPool, pool)
	}
	return fmt.Errorf("%s %q belongs to the Worker %q; on Homeflare its data lives with that Worker", what, label, resApp)
}

var d1IDRe = regexp.MustCompile(`^[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$`)

func convertBindings(app string, prev store.App, st store.State, meta Metadata) (converted, error) {
	c := converted{config: map[string]any{}, vars: map[string]store.Var{}, secrets: map[string]string{}}
	if prev.Runtime == store.PoolRuntime {
		c.pool = prev.Pool
	}
	keep := map[string]bool{}
	for _, k := range meta.KeepBindings {
		keep[k] = true
	}
	previous := map[string]map[string]any{}
	for _, bd := range prev.Bindings {
		if n, _ := bd["name"].(string); n != "" {
			previous[n] = bd
		}
	}
	if keep["plain_text"] || keep["json"] {
		for k, v := range prev.Vars {
			c.vars[k] = v
		}
	}

	var (
		dos, d1s, r2s, kvs, workflows, producers []map[string]any
		ratelimits, emails, services, loaders    []map[string]any
		secretsStore                             []map[string]any
		unsupported                              []string
	)
	for _, raw := range meta.Bindings {
		bd := raw
		name, _ := bd["name"].(string)
		typ, _ := bd["type"].(string)
		if typ == "inherit" {
			p, ok := previous[name]
			if !ok {
				return c, fmt.Errorf("binding %q inherits from the previous version, which doesn't have it", name)
			}
			bd = p
			typ, _ = bd["type"].(string)
		}
		str := func(k string) string { s, _ := bd[k].(string); return s }
		switch typ {
		case "plain_text":
			c.vars[name] = store.Var{Type: typ, Text: str("text")}
			continue // recorded through Vars
		case "json":
			j, err := json.Marshal(bd["json"])
			if err != nil {
				return c, err
			}
			c.vars[name] = store.Var{Type: typ, JSON: j}
			continue
		case "secret_text":
			c.secrets[name] = str("text")
			continue // stored as a Homeflare secret
		case "durable_object_namespace":
			if s := str("script_name"); s != "" && s != app {
				return c, fmt.Errorf("binding %q: Durable Objects of another Worker (%s) aren't supported on Homeflare", name, s)
			}
			dos = append(dos, map[string]any{"name": name, "class_name": str("class_name")})
		case "d1":
			// Newer wrangler sends database_id; Cloudflare's API documents id.
			id := str("id")
			if id == "" {
				id = str("database_id")
			}
			db := st.FindD1(id)
			if db == nil {
				// An id from elsewhere (the project's Cloudflare account):
				// on celld the database is a cell of this Worker's fleet,
				// so register it under that id.
				if !d1IDRe.MatchString(id) {
					return c, fmt.Errorf("binding %q: D1 database %q doesn't exist", name, id)
				}
				db = &store.D1Database{UUID: id, Name: id}
				c.newD1 = append(c.newD1, *db)
			}
			if err := mayBind("D1 database", db.Name, app, c.pool, db.App, db.Pool); err != nil {
				return c, fmt.Errorf("binding %q: %w", name, err)
			}
			d1s = append(d1s, map[string]any{"binding": name, "database_name": db.Name, "database_id": db.UUID})
			c.d1 = append(c.d1, db.UUID)
			bd = map[string]any{"name": name, "type": "d1", "id": db.UUID}
		case "r2_bucket":
			bucket := str("bucket_name")
			if bk := st.FindR2(bucket); bk != nil {
				if err := mayBind("R2 bucket", bucket, app, c.pool, bk.App, bk.Pool); err != nil {
					return c, fmt.Errorf("binding %q: %w", name, err)
				}
			}
			r2s = append(r2s, map[string]any{"binding": name, "bucket_name": bucket})
			c.r2 = append(c.r2, bucket)
		case "kv_namespace":
			id := str("namespace_id")
			if ns := st.FindKV(id); ns != nil {
				if err := mayBind("KV namespace", ns.Title, app, c.pool, ns.App, ns.Pool); err != nil {
					return c, fmt.Errorf("binding %q: %w", name, err)
				}
			}
			kvs = append(kvs, map[string]any{"binding": name, "id": id})
			c.kv = append(c.kv, id)
		case "workflow":
			if s := str("script_name"); s != "" && s != app {
				return c, fmt.Errorf("binding %q: Workflows of another Worker (%s) aren't supported on Homeflare", name, s)
			}
			workflows = append(workflows, map[string]any{"binding": name, "name": str("workflow_name"), "class_name": str("class_name")})
		case "queue":
			qn := str("queue_name")
			if q := st.FindQueue(qn); q != nil && q.App != "" && q.App != app {
				return c, fmt.Errorf("binding %q: queue %q belongs to the Worker %q; on Homeflare a queue lives with one Worker", name, qn, q.App)
			}
			c.queues = append(c.queues, qn)
			p := map[string]any{"binding": name, "queue": qn}
			if d, ok := bd["delivery_delay"]; ok && d != nil {
				p["delivery_delay"] = d
			}
			producers = append(producers, p)
		case "ratelimit":
			// Rate Limiting: counted on each node by jason-s13r/celld; the
			// conversion refuses it for a celld without the binding.
			ratelimits = append(ratelimits, map[string]any{"name": name, "namespace_id": bd["namespace_id"], "simple": bd["simple"]})
		case "secrets_store_secret":
			// Secrets Store: a secret read at run time from the store.
			secretsStore = append(secretsStore, map[string]any{"binding": name, "store_id": bd["store_id"], "secret_name": bd["secret_name"]})
		case "worker_loader":
			// Worker Loaders: Workers loaded from code at run time.
			loaders = append(loaders, map[string]any{"binding": name})
		case "service":
			// Service bindings: Workers of the same pool bind each other;
			// the runtime's conversion refuses them elsewhere.
			sv := map[string]any{"binding": name, "service": bd["service"]}
			if ep, ok := bd["entrypoint"].(string); ok && ep != "" {
				sv["entrypoint"] = ep
			}
			services = append(services, sv)
		case "send_email":
			// Email Sending: relayed to Cloudflare when HOMEFLARE_EMAIL is
			// on; the conversion refuses it otherwise.
			e := map[string]any{"name": name}
			for _, k := range []string{"destination_address", "allowed_destination_addresses", "allowed_sender_addresses"} {
				if v, ok := bd[k]; ok && v != nil {
					e[k] = v
				}
			}
			emails = append(emails, e)
		case "version_metadata":
			c.config["version_metadata"] = map[string]any{"binding": name}
		case "assets":
			c.assetsBinding = name
		case "images":
			// Images: workerd's binding, done by homeflare-media (workerd pools).
			c.config["images"] = map[string]any{"binding": name}
		case "browser":
			// Browser Rendering: homeflare-browser (workerd pools).
			c.config["browser"] = map[string]any{"binding": name}
		case "ai":
			// Workers AI: Homeflare's AI gateway (workerd pools).
			c.config["ai"] = map[string]any{"binding": name}
		case "media":
			// Media Transformations: served by homeflare-media when it's on;
			// the conversion refuses it otherwise.
			c.config["media"] = map[string]any{"binding": name}
		default:
			unsupported = append(unsupported, fmt.Sprintf("%s (%s)", name, typ))
			continue
		}
		c.bindings = append(c.bindings, bd)
	}
	if len(unsupported) > 0 {
		sort.Strings(unsupported)
		return c, fmt.Errorf("Homeflare doesn't support these bindings yet: %s", strings.Join(unsupported, ", "))
	}

	set := func(key string, list []map[string]any) {
		if len(list) > 0 {
			c.config[key] = list
		}
	}
	if len(dos) > 0 {
		c.config["durable_objects"] = map[string]any{"bindings": dos}
	}
	set("d1_databases", d1s)
	set("r2_buckets", r2s)
	set("kv_namespaces", kvs)
	set("workflows", workflows)
	set("ratelimits", ratelimits)
	set("services", services)
	set("worker_loaders", loaders)
	set("secrets_store_secrets", secretsStore)
	set("send_email", emails)
	if len(producers) > 0 {
		c.config["queues"] = map[string]any{"producers": producers}
	}
	if len(c.vars) > 0 {
		vars := map[string]any{}
		for k, v := range c.vars {
			if v.Type == "json" {
				vars[k] = json.RawMessage(v.JSON)
			} else {
				vars[k] = v.Text
			}
		}
		c.config["vars"] = vars
	}
	return c, nil
}

// mergeSteps folds several migration steps into one tagged migration.
func mergeSteps(tag string, steps []map[string]any) map[string]any {
	out := map[string]any{"tag": tag}
	for _, step := range steps {
		for k, v := range step {
			list, ok := v.([]any)
			if !ok {
				out[k] = v
				continue
			}
			prevList, _ := out[k].([]any)
			out[k] = append(prevList, list...)
		}
	}
	return out
}

// SealSecrets encrypts upload secrets for the store.
func SealSecrets(c *secrets.Cipher, app string, values map[string]string, now time.Time) map[string]store.Secret {
	out := map[string]store.Secret{}
	for k, v := range values {
		out[k] = store.Secret{Ciphertext: c.Seal(app, k, v), ModifiedOn: now}
	}
	return out
}

// newQueueID makes a queue id like Cloudflare's (32 hex characters).
func newQueueID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
