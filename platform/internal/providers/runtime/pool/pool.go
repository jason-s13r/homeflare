// Package pool is the workerd pool runtime: Workers grouped into pools, each
// pool one workerd cluster with its own bucket, cluster key, network and
// instances, serving every Worker of the pool. The pool's D1 databases, KV
// namespaces and R2 buckets are workerd's own bundled Workers in the pool's
// base config, so any Worker of the pool can bind any of them. Everything
// durable is in the pool's bucket; an instance's volume is a cache.
//
// Stock workerd: Homeflare writes configs, publishes each app as a cluster
// deployment (`workerd deploy`), and restarts the instances one at a time,
// since an instance reads the catalog only when it starts.
package pool

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jason-s13r/homeflare/platform/internal/safepath"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime/celld"
	"github.com/jason-s13r/homeflare/platform/internal/providers/s3"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// Info is what the provider needs to know about a pool from the store.
type Info struct {
	Pool store.Pool
	Apps []string // its running apps
	// KV and R2 are the pool's namespace ids and bucket names.
	KV, R2 []string
}

// Runtime deploys apps to workerd pools.
type Runtime struct {
	// Root holds each pool's directory (<Root>/<pool>), which its instances
	// mount at /pool, and the pools' keys (<Root>/.keys).
	Root string
	// Volume is the platform's data volume and Subdir Root's path in it.
	Volume, Subdir string
	Image          string // the runtime image, with workerd
	// Schedules are an app's Workflow schedules (by Workflow name), which
	// Wrangler sends apart from the Worker's config.
	Schedules func(app string) map[string][]string
	// Containers is the pools' container engine; nil: no containers.
	Containers *Containers
	Workerd    string // workerd, for `workerd deploy`
	Esbuild    string
	Units      Units
	// S3 is the platform's own client (root keys): it creates the pools'
	// buckets and keys. Endpoint is how instances reach the store.
	S3       *s3.Client
	Endpoint string
	// PoolOf names the app's pool; Lookup describes a pool.
	PoolOf func(app string) string
	// CelldIDs reports whether an app keeps celld's namespace keys (it was
	// converted from celld).
	CelldIDs func(app string) bool
	Lookup   func(pool string) (Info, bool)
	// Telemetry is the URL the tail Worker posts events to, and Token each
	// app's token. Hosts are Homeflare's own hostnames, for the egress.
	// Usage is where pools' meter sinks post counts (<Usage>/<pool>),
	// with Token(UsageSubject(pool)).
	Usage     string
	Telemetry string
	// Email is each app's place on Homeflare's email relay
	// (CELLD_EMAIL_URL, CELLD_EMAIL_TOKEN); nil: no relay.
	Email func(app string) map[string]string
	// Media is Homeflare's media service (CELLD_MEDIA_URL); empty: none.
	// Browser is its browser service (HOMEFLARE_BROWSER_URL); empty: none.
	Browser string
	Media   string
	Token   func(app string) string
	Hosts   func() []string
	HTTP    *http.Client
	Now     func() time.Time

	mu    sync.Mutex
	dirty map[string]bool // pools whose instances must restart
}

var (
	_ runtime.Runtime   = (*Runtime)(nil)
	_ runtime.Lifecycle = (*Runtime)(nil)
	_ runtime.D1Files   = (*Runtime)(nil)
)

// ErrUnsupported is returned for config a pool can't run yet.
var ErrUnsupported = errors.New("not supported in a workerd pool yet")

func (r *Runtime) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runtime) client() *http.Client {
	if r.HTTP != nil {
		return r.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (r *Runtime) poolDir(pool string) string { return filepath.Join(r.Root, pool) }

// appDir is where an app's deployments are in its pool, if both names are
// safe as path elements (they're checked when made, too).
func (r *Runtime) appDir(pool, app string) (string, error) {
	return safepath.Join(r.Root, pool, "apps", app)
}

// Containers is what pools need for Durable Objects' containers: the host
// Podman socket the pool engine relays to, the engine binary to copy into
// each pool, an image with nft for the fences, the rootless network
// namespace the containers networks' bridges live in, the egress sidecar's
// image, the registry and a pull credential for it, the machine's
// container memory budget (MiB; 0: none), and the classes that run a
// nested engine (diffinery's CI runners, say).
type Containers struct {
	Socket, EngineBin, FenceImage, RootlessNetns, Sidecar string
	Registry, RegistryAuth                                string
	// EdgeDNAT sends containers' connections to this machine's LAN address
	// to Caddy's Workers-only listener: "<ip>:443=homeflare:8444".
	EdgeDNAT       string
	MemoryBudgetMB int
	Privileged     []string
}

// Bucket is the pool's bucket name.
func Bucket(pool string) string { return "homeflare-pool-" + pool }

// keys are a pool's secrets, kept outside the directory its instances mount.
type keys struct {
	Cluster string `json:"cluster"`
	// Door is the key between the admin Worker and the door each app's
	// deployment has to its Durable Objects (see doorJS).
	Door      string `json:"door,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	SecretKey string `json:"secret_key,omitempty"`
}

func (r *Runtime) keyFile(pool string) string { return filepath.Join(r.Root, ".keys", pool+".json") }

// keys reads the pool's keys, making any that are missing: a cluster key,
// and a bucket key limited to the pool's bucket (when the store can make
// one; else the instances use the platform's own).
func (r *Runtime) keys(ctx context.Context, pool string) (keys, error) {
	var k keys
	b, err := os.ReadFile(r.keyFile(pool))
	if err == nil {
		if err := json.Unmarshal(b, &k); err != nil {
			return k, fmt.Errorf("%s: %w", r.keyFile(pool), err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return k, err
	}
	changed := false
	if k.Cluster == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return k, err
		}
		k.Cluster, changed = hex.EncodeToString(buf), true
	}
	if k.Door == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return k, err
		}
		k.Door, changed = hex.EncodeToString(buf), true
	}
	if k.AccessKey == "" && r.S3 != nil {
		key, secret, err := r.S3.CreateAccessKey(ctx, s3.NewKey{
			Name:        "homeflare-pool-" + pool,
			Description: "Homeflare workerd pool " + pool + ": its bucket only",
			Buckets:     []string{Bucket(pool)},
		})
		switch {
		case err == nil:
			k.AccessKey, k.SecretKey, changed = key.AccessKey, secret, true
		case errors.Is(err, s3.ErrNoAdmin):
			// Not RustFS: the instances use the platform's keys.
		default:
			return k, fmt.Errorf("create the pool's bucket key: %w", err)
		}
	}
	if changed {
		if err := os.MkdirAll(filepath.Dir(r.keyFile(pool)), 0o700); err != nil {
			return k, err
		}
		b, _ := json.Marshal(k)
		if err := os.WriteFile(r.keyFile(pool), b, 0o600); err != nil {
			return k, err
		}
	}
	return k, nil
}

func (r *Runtime) markDirty(pool string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dirty == nil {
		r.dirty = map[string]bool{}
	}
	r.dirty[pool] = true
}

func (r *Runtime) takeDirty(pool string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.dirty[pool]
	delete(r.dirty, pool)
	return d
}

func (r *Runtime) pool(app string) (Info, error) {
	name := ""
	if r.PoolOf != nil {
		name = r.PoolOf(app)
	}
	if name == "" {
		return Info{}, fmt.Errorf("%s isn't in a pool", app)
	}
	info, ok := r.Lookup(name)
	if !ok {
		return Info{}, fmt.Errorf("pool %s doesn't exist", name)
	}
	return info, nil
}

// unsupported are config keys a pool can't run yet, and why.
var unsupported = map[string]string{}

// Deploy bundles the app, writes its deployment and publishes it to the
// pool's bucket. The instances serve it once they restart (Ensure).
func (r *Runtime) Deploy(ctx context.Context, req runtime.DeployRequest) (runtime.DeployResult, error) {
	info, err := r.pool(req.App)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	pool := info.Pool.Name
	cfg, err := wrangler.Load(req.ProjectDir)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	if cfg, err = cfg.ForEnv(req.Env); err != nil {
		return runtime.DeployResult{}, err
	}
	conv, err := celld.Convert(cfg, celld.Options{
		Name: req.App, Secrets: req.Secrets, Crons: req.Crons,
		VersionID: req.VersionID, VersionTag: req.VersionTag, VersionTime: req.VersionTime,
		Vars: req.Vars, QueueConsumers: req.QueueConsumers, JSONVars: true,
		// The pool runs workerd's own rate limit Worker, and its own
		// send_email binding to the relay.
		Features: map[string]bool{"ratelimits": true, "send-email": true, "media": true, "secrets-store": true, "ai": true, "browser": r.Browser != "", "images": r.Media != ""}, Email: r.Email != nil, Media: r.Media != "",
		Containers: r.Containers != nil, ContainerApps: req.Containers,
	})
	if err != nil {
		return runtime.DeployResult{}, err
	}
	var bad []string
	for k := range conv.Config {
		if what, ok := unsupported[k]; ok {
			bad = append(bad, fmt.Sprintf("%q (%s)", k, what))
		}
	}
	if len(req.Containers) > 0 && r.Containers == nil {
		bad = append(bad, "container applications (HOMEFLARE_CONTAINERS=on)")
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return runtime.DeployResult{}, fmt.Errorf("%w: %s", ErrUnsupported, strings.Join(bad, ", "))
	}

	version := sanitize(req.VersionID)
	if version == "" {
		version = r.now().UTC().Format("20060102T150405")
	}
	if !safepath.Name(pool) || !safepath.Name(req.App) || !safepath.Name(version) {
		return runtime.DeployResult{}, fmt.Errorf("pool %q, Worker %q or version %q can't be part of a file path", pool, req.App, version)
	}
	appDir, err := r.appDir(pool, req.App)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	dir := filepath.Join(appDir, version)
	_ = os.RemoveAll(dir)
	main, _ := conv.Config["main"].(string)
	noBundle, _ := conv.Config["no_bundle"].(bool)
	if main == "" {
		return runtime.DeployResult{}, fmt.Errorf("%w: a Worker without main (assets only)", ErrUnsupported)
	}
	bopts := BundleOptions{Define: map[string]string{}}
	if d, ok := conv.Config["define"].(map[string]any); ok {
		for k, v := range d {
			bopts.Define[k] = fmt.Sprint(v)
		}
	}
	if bopts.Rules, err = ParseRules(conv.Config["rules"]); err != nil {
		return runtime.DeployResult{}, err
	}
	mods, err := Bundle(r.Esbuild, req.ProjectDir, main, noBundle, dir, bopts)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	app, err := appFromConfig(req.App, conv.Config)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	app.Modules = mods
	if r.CelldIDs != nil {
		app.CelldIDs = r.CelldIDs(req.App)
	}
	// A queue has one consumer, as on Cloudflare.
	for _, other := range info.Apps {
		if other == req.App {
			continue
		}
		for _, qc := range r.consumers(pool, other) {
			for _, mine := range app.Consumers {
				if mine.Queue == qc.Queue {
					return runtime.DeployResult{}, fmt.Errorf("%w: the queue %s already has a consumer, the Worker %s", ErrUnsupported, qc.Queue, other)
				}
			}
		}
	}
	for _, wf := range app.Workflows {
		if !wf.own(req.App) && !slices.Contains(info.Apps, wf.Script) {
			return runtime.DeployResult{}, fmt.Errorf("%w: the Workflow binding %s: %q isn't a Worker of the pool %s", ErrUnsupported, wf.Binding, wf.Script, pool)
		}
	}
	for _, sb := range app.Services {
		if sb.Service != req.App && !slices.Contains(info.Apps, sb.Service) {
			return runtime.DeployResult{}, fmt.Errorf("%w: the service binding %s: %q isn't a Worker of the pool %s (pool Workers bind only each other)", ErrUnsupported, sb.Name, sb.Service, pool)
		}
	}
	k, err := r.keys(ctx, pool)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	app.Door = k.Door
	if r.Email != nil {
		env := r.Email(req.App)
		app.EmailURL, app.EmailToken = env["CELLD_EMAIL_URL"], env["CELLD_EMAIL_TOKEN"]
	}
	if u, err := url.Parse(r.Telemetry); err == nil && r.Telemetry != "" && r.Token != nil {
		app.SecretsURL = u.Scheme + "://" + u.Host + "/runtime/secrets-store/" + url.PathEscape(req.App)
		app.PlatformToken = r.Token(req.App)
		app.AIURL = u.Scheme + "://" + u.Host + "/runtime/ai/" + url.PathEscape(req.App)
	}
	if a, ok := conv.Config["assets"].(map[string]any); ok {
		src, _ := a["directory"].(string)
		if src != "" {
			if err := copyDir(filepath.Join(req.ProjectDir, src), filepath.Join(dir, "assets")); err != nil {
				return runtime.DeployResult{}, fmt.Errorf("assets: %w", err)
			}
			app.Assets = "/pool/apps/" + req.App + "/" + version + "/assets"
			app.AssetsBinding, _ = a["binding"].(string)
			app.AssetsConfig = assetsConfig(a)
		}
	}
	if err := r.containerClasses(&app, pool, conv.Config["containers"]); err != nil {
		return runtime.DeployResult{}, err
	}
	text, err := AppConfig(app)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	classes := map[string]string{}
	for _, c := range app.Classes {
		classes[c.Name] = app.ClassKey(c)
	}
	cb, _ := json.Marshal(classes)
	if err := os.WriteFile(filepath.Join(dir, classesFile), cb, 0o644); err != nil {
		return runtime.DeployResult{}, err
	}
	if len(app.Consumers) > 0 {
		qb, _ := json.Marshal(app.Consumers)
		if err := os.WriteFile(filepath.Join(dir, queuesFile), qb, 0o644); err != nil {
			return runtime.DeployResult{}, err
		}
	}
	if len(app.Containers) > 0 {
		byKey := map[string]ContainerClass{}
		for _, c := range app.Classes {
			if cc, ok := app.Containers[c.Name]; ok {
				byKey[app.ClassKey(c)] = cc
			}
		}
		cb, _ := json.Marshal(byKey)
		if err := os.WriteFile(filepath.Join(dir, containersFile), cb, 0o644); err != nil {
			return runtime.DeployResult{}, err
		}
	}
	schedules := map[string][]string{}
	for _, wf := range app.Workflows {
		if wf.own(app.Name) && len(wf.Schedules) > 0 {
			schedules[wf.Name] = wf.Schedules
		}
	}
	if len(schedules) > 0 {
		sb, _ := json.Marshal(schedules)
		if err := os.WriteFile(filepath.Join(dir, schedulesFile), sb, 0o644); err != nil {
			return runtime.DeployResult{}, err
		}
	}
	if len(app.Crons) > 0 {
		cr, _ := json.Marshal(app.Crons)
		if err := os.WriteFile(filepath.Join(dir, cronsFile), cr, 0o644); err != nil {
			return runtime.DeployResult{}, err
		}
	}
	capnp := filepath.Join(dir, "app.capnp")
	if err := os.WriteFile(capnp, []byte(text), 0o600); err != nil {
		return runtime.DeployResult{}, err
	}
	if _, err := r.infra(ctx, pool); err != nil {
		return runtime.DeployResult{}, err
	}
	if err := r.publish(ctx, pool, req.App, capnp); err != nil {
		return runtime.DeployResult{}, err
	}
	// current -> this version; keep the one before for instances still on it.
	cur := filepath.Join(appDir, "current")
	prev, _ := os.Readlink(cur)
	tmp := cur + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(version, tmp); err != nil {
		return runtime.DeployResult{}, err
	}
	if err := os.Rename(tmp, cur); err != nil {
		return runtime.DeployResult{}, err
	}
	prune(appDir, version, prev)
	r.markDirty(pool)
	return runtime.DeployResult{RuntimeVersion: version, Routes: conv.Routes, Warnings: conv.Warnings}, nil
}

// sanitize keeps a version id usable as a directory name.
func sanitize(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// prune removes the app's versions other than keep.
func prune(appDir string, keep ...string) {
	entries, err := os.ReadDir(appDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "current" {
			continue
		}
		if !contains(keep, e.Name()) {
			_ = os.RemoveAll(filepath.Join(appDir, e.Name()))
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s && s != "" {
			return true
		}
	}
	return false
}

// assetsConfig is the assets service's config from Wrangler's assets.
func assetsConfig(a map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"html_handling", "not_found_handling", "run_worker_first"} {
		if v, ok := a[k]; ok {
			out[k] = v
		}
	}
	return out
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		// Walked from src, rel stays inside it; refuse it otherwise.
		if err != nil || strings.Contains(rel, "..") {
			return fmt.Errorf("%s is outside %s", p, src)
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

// appFromConfig reads the bindings and classes of a converted config.
func appFromConfig(name string, c map[string]any) (App, error) {
	a := App{Name: name, Vars: map[string]any{}}
	a.CompatibilityDate, _ = c["compatibility_date"].(string)
	if a.CompatibilityDate == "" {
		a.CompatibilityDate = "2026-01-01"
	}
	for _, f := range list(c["compatibility_flags"]) {
		if s, ok := f.(string); ok {
			a.CompatibilityFlags = append(a.CompatibilityFlags, s)
		}
	}
	if vars, ok := c["vars"].(map[string]any); ok {
		for k, v := range vars {
			a.Vars[k] = v
		}
	}
	for _, d := range list(c["d1_databases"]) {
		m, _ := d.(map[string]any)
		id := firstString(m, "database_id", "database_name", "binding")
		a.D1 = append(a.D1, Binding{Name: str0(m["binding"]), ID: id})
	}
	for _, k := range list(c["kv_namespaces"]) {
		m, _ := k.(map[string]any)
		a.KV = append(a.KV, Binding{Name: str0(m["binding"]), ID: firstString(m, "id", "binding")})
	}
	for _, b := range list(c["r2_buckets"]) {
		m, _ := b.(map[string]any)
		a.R2 = append(a.R2, Binding{Name: str0(m["binding"]), ID: firstString(m, "bucket_name", "binding")})
	}
	if do, ok := c["durable_objects"].(map[string]any); ok {
		for _, b := range list(do["bindings"]) {
			m, _ := b.(map[string]any)
			a.DOs = append(a.DOs, DOBinding{Name: str0(m["name"]), Class: str0(m["class_name"]), Script: str0(m["script_name"])})
		}
	}
	for _, sv := range list(c["services"]) {
		m, _ := sv.(map[string]any)
		a.Services = append(a.Services, ServiceBinding{Name: str0(m["binding"]), Service: str0(m["service"]), Entrypoint: str0(m["entrypoint"])})
	}
	for _, r := range list(c["ratelimits"]) {
		m, _ := r.(map[string]any)
		simple, _ := m["simple"].(map[string]any)
		limit, _ := simple["limit"].(float64)
		period, _ := simple["period"].(float64)
		if period != 10 && period != 60 {
			return a, fmt.Errorf("ratelimits: %s: simple.period must be 10 or 60", str0(m["name"]))
		}
		a.RateLimits = append(a.RateLimits, RateLimit{Name: str0(m["name"]), Namespace: fmt.Sprint(m["namespace_id"]), Limit: int(limit), Period: int(period)})
	}
	if q, ok := c["queues"].(map[string]any); ok {
		for _, p := range list(q["producers"]) {
			m, _ := p.(map[string]any)
			a.Producers = append(a.Producers, Binding{Name: str0(m["binding"]), ID: str0(m["queue"])})
		}
		var consumers []any
		switch v := q["consumers"].(type) {
		case []any:
			consumers = v
		case []map[string]any:
			for _, m := range v {
				consumers = append(consumers, m)
			}
		}
		for _, x := range consumers {
			m, _ := x.(map[string]any)
			if t, _ := m["type"].(string); t == "http_pull" {
				return a, fmt.Errorf("queues: %s: pull consumers aren't supported in a pool", str0(m["queue"]))
			}
			qc := QueueConsumer{Queue: str0(m["queue"]), Settings: map[string]any{}}
			for from, to := range map[string]string{
				"max_batch_size": "maxBatchSize", "max_batch_timeout": "maxBatchTimeout", "max_retries": "maxRetries",
				"dead_letter_queue": "deadLetterQueue", "retry_delay": "retryDelay", "max_concurrency": "maxConcurrency",
			} {
				if v, ok := m[from]; ok && v != nil {
					qc.Settings[to] = v
				}
			}
			if qc.Queue != "" {
				a.Consumers = append(a.Consumers, qc)
			}
		}
	}
	if m, ok := c["images"].(map[string]any); ok {
		if b := str0(m["binding"]); b != "" {
			a.Images = b
		}
	}
	if m, ok := c["browser"].(map[string]any); ok {
		if b := str0(m["binding"]); b != "" {
			a.Browser = b
		}
	}
	if m, ok := c["ai"].(map[string]any); ok {
		if b := str0(m["binding"]); b != "" {
			a.AI = b
		}
	}
	if m, ok := c["media"].(map[string]any); ok {
		if b := str0(m["binding"]); b != "" {
			a.Media = append(a.Media, b)
		}
	}
	for _, x := range list(c["send_email"]) {
		m, _ := x.(map[string]any)
		e := EmailBinding{Name: str0(m["name"]), Config: map[string]any{}}
		for _, k := range []string{"destination_address", "allowed_destination_addresses", "allowed_sender_addresses"} {
			if v, ok := m[k]; ok && v != nil {
				e.Config[k] = v
			}
		}
		a.Emails = append(a.Emails, e)
	}
	for _, x := range list(c["secrets_store_secrets"]) {
		m, _ := x.(map[string]any)
		ref := SecretRef{Binding: str0(m["binding"]), StoreID: str0(m["store_id"]), Name: str0(m["secret_name"])}
		if ref.Binding == "" || ref.StoreID == "" || ref.Name == "" {
			return a, fmt.Errorf("secrets_store_secrets: each needs binding, store_id and secret_name")
		}
		a.SecretsStore = append(a.SecretsStore, ref)
	}
	for _, x := range list(c["worker_loaders"]) {
		m, _ := x.(map[string]any)
		if b := str0(m["binding"]); b != "" {
			a.Loaders = append(a.Loaders, b)
		}
	}
	for _, x := range list(c["workflows"]) {
		m, _ := x.(map[string]any)
		wf := Workflow{Binding: str0(m["binding"]), Name: str0(m["name"]), ClassName: str0(m["class_name"]), Script: str0(m["script_name"]), Settings: map[string]any{}}
		switch v := m["schedules"].(type) {
		case string:
			wf.Schedules = []string{v}
		case []any:
			for _, x := range v {
				wf.Schedules = append(wf.Schedules, str0(x))
			}
		}
		if len(wf.Schedules) > 0 && !wf.own(name) {
			return a, fmt.Errorf("workflows: %s: schedules belong in the Worker that defines it (%s)", wf.Name, wf.Script)
		}
		if l, ok := m["limits"].(map[string]any); ok && l["steps"] != nil {
			wf.Settings["steps"] = l["steps"]
		}
		if r, ok := m["default_retention"].(map[string]any); ok {
			wf.Settings["retention"] = map[string]any{"success": r["success_retention"], "error": r["error_retention"]}
		}
		a.Workflows = append(a.Workflows, wf)
	}
	if t, ok := c["triggers"].(map[string]any); ok {
		// The stored crons arrive as []string, a project's as []any.
		crons, _ := t["crons"].([]string)
		for _, e := range list(t["crons"]) {
			if s, ok := e.(string); ok {
				crons = append(crons, s)
			}
		}
		for _, s := range crons {
			if s != "" {
				a.Crons = append(a.Crons, s)
			}
		}
	}
	classes, err := doClasses(c)
	if err != nil {
		return a, err
	}
	a.Classes = classes
	for _, x := range a.D1 {
		if x.Name == "" {
			return a, fmt.Errorf("d1_databases: a binding has no name")
		}
	}
	return a, nil
}

// doClasses are the classes the migrations leave, each with its storage
// key: its first name, which a rename keeps.
func doClasses(c map[string]any) ([]DOClass, error) {
	type cls struct {
		key string
		sql bool
	}
	live := map[string]cls{}
	var order []string
	for _, mig := range list(c["migrations"]) {
		m, _ := mig.(map[string]any)
		for _, k := range []string{"new_sqlite_classes", "new_classes"} {
			for _, n := range list(m[k]) {
				s := str0(n)
				if _, ok := live[s]; !ok {
					order = append(order, s)
				}
				live[s] = cls{key: s, sql: k == "new_sqlite_classes"}
			}
		}
		for _, rn := range list(m["renamed_classes"]) {
			rm, _ := rn.(map[string]any)
			from, to := str0(rm["from"]), str0(rm["to"])
			if old, ok := live[from]; ok {
				delete(live, from)
				live[to] = old
				order = append(order, to)
			}
		}
		for _, n := range list(m["deleted_classes"]) {
			delete(live, str0(n))
		}
		if len(list(m["transferred_classes"])) > 0 {
			return nil, fmt.Errorf("%w: transferred_classes", ErrUnsupported)
		}
	}
	// Classes bound without a migration (as wrangler dev allows) are SQLite.
	if do, ok := c["durable_objects"].(map[string]any); ok {
		for _, b := range list(do["bindings"]) {
			m, _ := b.(map[string]any)
			if s := str0(m["script_name"]); s != "" {
				continue
			}
			n := str0(m["class_name"])
			if _, ok := live[n]; !ok && n != "" {
				live[n] = cls{key: n, sql: true}
				order = append(order, n)
			}
		}
	}
	var out []DOClass
	seen := map[string]bool{}
	for _, n := range order {
		v, ok := live[n]
		if !ok || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, DOClass{Name: n, Key: v.key, SQL: v.sql})
	}
	return out, nil
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func str0(v any) string {
	s, _ := v.(string)
	return s
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// s3Env is the environment `workerd deploy` and the instances reach the
// pool's bucket with.
func (r *Runtime) s3Env(k keys) map[string]string {
	env := map[string]string{"AWS_ENDPOINT_URL": r.Endpoint}
	if r.S3 != nil {
		env["AWS_REGION"] = r.S3.Region
		env["AWS_ACCESS_KEY_ID"], env["AWS_SECRET_ACCESS_KEY"] = r.S3.AccessKey, r.S3.SecretKey
	}
	if k.AccessKey != "" {
		env["AWS_ACCESS_KEY_ID"], env["AWS_SECRET_ACCESS_KEY"] = k.AccessKey, k.SecretKey
	}
	return env
}

// publish runs `workerd deploy` for the app's deployment.
func (r *Runtime) publish(ctx context.Context, pool, app, capnp string) error {
	k, err := r.keys(ctx, pool)
	if err != nil {
		return err
	}
	env := r.s3Env(k)
	// The platform reaches the store at its own endpoint.
	if r.S3 != nil && r.S3.Endpoint != "" {
		env["AWS_ENDPOINT_URL"] = r.S3.Endpoint
	}
	cmd := exec.CommandContext(ctx, r.Workerd, "deploy", "--experimental", capnp, "app",
		"--name", app, "--bucket", "s3://"+Bucket(pool))
	cmd.Dir = filepath.Dir(capnp)
	cmd.Env = os.Environ()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("workerd deploy: %w\n%s", err, strings.TrimSpace(out.String()))
	}
	return nil
}

// infra makes the pool's bucket and keys, and writes its base config and
// units. It reports whether the instances must restart for a change.
func (r *Runtime) infra(ctx context.Context, pool string) (bool, error) {
	info, ok := r.Lookup(pool)
	if !ok {
		return false, fmt.Errorf("pool %s doesn't exist", pool)
	}
	if r.S3 != nil {
		if err := r.S3.EnsureBucket(ctx, Bucket(pool)); err != nil {
			return false, fmt.Errorf("pool bucket: %w", err)
		}
	}
	k, err := r.keys(ctx, pool)
	if err != nil {
		return false, err
	}
	dir := r.poolDir(pool)
	if err := os.MkdirAll(filepath.Join(dir, "apps"), 0o755); err != nil {
		return false, err
	}
	base := Base{Bucket: "s3://" + Bucket(pool), Telemetry: r.Telemetry, Tokens: map[string]string{}, KV: info.KV, R2: info.R2, Door: k.Door}
	if r.Usage != "" && r.Token != nil {
		base.Usage = strings.TrimSuffix(r.Usage, "/") + "/" + pool
		base.UsageToken = r.Token(UsageSubject(pool))
	}
	var containers map[string]ContainerClass // by class key, the pool's
	for _, app := range info.Apps {
		cur, perr := safepath.Join(dir, "apps", app, "current")
		if perr != nil {
			continue
		}
		if _, err := os.Stat(cur); err != nil {
			continue // not deployed yet
		}
		_, err := os.Stat(filepath.Join(cur, "assets"))
		base.Routes = append(base.Routes, Route{App: app, Assets: err == nil})
		for _, qc := range r.consumers(pool, app) {
			if base.Consumers == nil {
				base.Consumers = map[string]PoolConsumer{}
			}
			base.Consumers[qc.Queue] = PoolConsumer{App: app, Settings: qc.Settings}
		}
		if b, err := os.ReadFile(filepath.Join(cur, cronsFile)); err == nil {
			var crons []string
			if json.Unmarshal(b, &crons) == nil && len(crons) > 0 {
				if base.Crons == nil {
					base.Crons = map[string][]string{}
				}
				base.Crons[app] = crons
			}
		}
		sc := map[string][]string{}
		if b, err := os.ReadFile(filepath.Join(cur, schedulesFile)); err == nil {
			_ = json.Unmarshal(b, &sc)
		}
		if r.Schedules != nil {
			for wf, crons := range r.Schedules(app) {
				sc[wf] = crons
			}
		}
		if len(sc) > 0 {
			if base.Schedules == nil {
				base.Schedules = map[string]map[string][]string{}
			}
			base.Schedules[app] = sc
		}
		if r.Token != nil {
			base.Tokens[app] = r.Token(app)
		}
		if b, err := os.ReadFile(filepath.Join(cur, containersFile)); err == nil {
			var cs map[string]ContainerClass
			if json.Unmarshal(b, &cs) == nil {
				for k, v := range cs {
					if containers == nil {
						containers = map[string]ContainerClass{}
					}
					containers[k] = v
				}
			}
		}
	}
	if r.Hosts != nil {
		base.Hosts = r.Hosts()
	}
	base.Media = r.Media
	base.Browser = r.Browser
	if r.Email != nil {
		base.EmailRelay = r.Email("")["CELLD_EMAIL_URL"]
	}
	files := map[string]string{
		"base.capnp": BaseConfig(base),
		"router.js":  routerJS, "tail.js": tailJS, "egress.js": egressJS, "admin.js": adminJS, "sink.js": sinkJS,
		doorLibFile: doorJS,
	}
	if containers != nil && r.Containers != nil {
		cb, _ := json.Marshal(containers)
		files[containersFile] = string(cb)
		if err := r.copyEngine(dir); err != nil {
			return false, fmt.Errorf("pool engine: %w", err)
		}
	}
	changed := false
	if _, ok := files[containersFile]; !ok {
		// No container apps are left: the engine and its network go too.
		if err := os.Remove(filepath.Join(dir, containersFile)); err == nil {
			changed = true
		} else if !os.IsNotExist(err) {
			return false, err
		}
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if cur, err := os.ReadFile(p); err == nil && string(cur) == body {
			continue
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return false, err
		}
		changed = true
	}
	if r.Units == nil {
		return changed, errNoUnits
	}
	env := r.s3Env(k)
	env["WORKERD_CLUSTER_KEY"] = k.Cluster
	env["WORKERD_SHUTDOWN_DELAY_MS"] = "2000"
	units := map[string]string{Network(pool) + ".network": NetworkFile(pool)}
	engine := containers != nil && r.Containers != nil
	if engine {
		units[ContainersNetwork(pool)+".network"] = ContainersNetworkFile(pool)
	}
	for n := 1; n <= info.Pool.InstanceCount(); n++ {
		spec := InstanceSpec{
			Pool: pool, N: n, Image: r.Image, Volume: r.Volume,
			Subdir: filepath.ToSlash(filepath.Join(r.Subdir, pool)), Env: env,
			MemoryMB: info.Pool.MemoryMB, CPUWeight: info.Pool.CPUWeight,
		}
		if engine {
			spec.EngineSocket, spec.EngineEnv = r.Containers.Socket, r.engineEnv(pool, Instance(pool, n))
		}
		units[Instance(pool, n)+".container"] = InstanceFile(spec)
	}
	unitsChanged, err := r.Units.Apply(ctx, pool, units)
	if err != nil {
		return false, err
	}
	return changed || unitsChanged, nil
}

// Ensure brings the app's pool up to date: its config and units written, its
// instances running, and restarted one at a time if a deploy or a change
// needs it.
func (r *Runtime) Ensure(ctx context.Context, app string) error {
	info, err := r.pool(app)
	if err != nil {
		return err
	}
	return r.EnsurePool(ctx, info.Pool.Name)
}

// EnsurePool is Ensure for a whole pool.
func (r *Runtime) EnsurePool(ctx context.Context, pool string) error {
	changed, err := r.infra(ctx, pool)
	if err != nil {
		return err
	}
	info, _ := r.Lookup(pool)
	// Quadlet's network unit makes the network; the pod joins it before
	// an instance starts, so Caddy reaches instances as soon as they serve.
	if err := r.Units.Start(ctx, Network(pool)+"-network.service"); err != nil {
		return fmt.Errorf("make network %s: %w", Network(pool), err)
	}
	if err := r.Units.Join(ctx, Network(pool)); err != nil {
		return fmt.Errorf("join %s: %w", Network(pool), err)
	}
	if _, err := os.Stat(filepath.Join(r.poolDir(pool), containersFile)); err == nil && r.Containers != nil {
		if err := r.Units.Start(ctx, ContainersNetwork(pool)+"-network.service"); err != nil {
			return fmt.Errorf("make network %s: %w", ContainersNetwork(pool), err)
		}
	}
	restart := r.takeDirty(pool) || changed
	for n := 1; n <= info.Pool.InstanceCount(); n++ {
		unit := unitName(pool, n)
		state, _ := r.Units.State(ctx, unit)
		running := state == "active" || state == "activating"
		switch {
		case !running:
			if err := r.Units.Start(ctx, unit); err != nil {
				r.markDirty(pool)
				return err
			}
		case restart:
			if err := r.Units.Restart(ctx, unit); err != nil {
				r.markDirty(pool)
				return err
			}
		default:
			continue
		}
		// The next instance waits until this one serves again, so one
		// always does (with two or more instances).
		if err := r.waitReady(ctx, Instance(pool, n)); err != nil {
			r.markDirty(pool)
			return err
		}
	}
	return nil
}

// waitReady waits for the instance's admin port to answer.
func (r *Runtime) waitReady(ctx context.Context, host string) error {
	deadline := time.Now().Add(90 * time.Second)
	url := fmt.Sprintf("http://%s:%d/ready", host, AdminPort)
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			if err == nil {
				err = fmt.Errorf("HTTP %d", res.StatusCode)
			}
			return fmt.Errorf("%s didn't come up: %v", host, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (r *Runtime) Status(ctx context.Context, app string) (runtime.AppStatus, error) {
	st := runtime.AppStatus{App: app, State: "unknown"}
	info, err := r.pool(app)
	if err != nil || r.Units == nil {
		return st, err
	}
	active := 0
	for n := 1; n <= info.Pool.InstanceCount(); n++ {
		if s, _ := r.Units.State(ctx, unitName(info.Pool.Name, n)); s == "active" {
			active++
		}
	}
	switch {
	case active == info.Pool.InstanceCount():
		st.State, st.Active = "active", true
	case active > 0:
		st.State, st.Active = "degraded", true
	default:
		st.State = "inactive"
	}
	return st, nil
}

// PoolState is how many of the pool's instances are running, of how many.
func (r *Runtime) PoolState(ctx context.Context, pool string) (active, total int) {
	info, ok := r.Lookup(pool)
	if !ok || r.Units == nil {
		return 0, 0
	}
	total = info.Pool.InstanceCount()
	for n := 1; n <= total; n++ {
		if s, _ := r.Units.State(ctx, unitName(pool, n)); s == "active" {
			active++
		}
	}
	return active, total
}

// DeletePool removes an empty pool's instances, networks, files, bucket
// (and every object left in it: Durable Objects of Workers deleted
// without their data) and bucket key. The caller checks it's empty.
func (r *Runtime) DeletePool(ctx context.Context, pool string) error {
	if r.Units != nil {
		if err := r.Units.RemovePool(ctx, pool); err != nil {
			return fmt.Errorf("remove the pool's units: %w", err)
		}
	}
	var k keys
	if b, err := os.ReadFile(r.keyFile(pool)); err == nil {
		_ = json.Unmarshal(b, &k)
	}
	if r.S3 != nil {
		if _, err := r.S3.DeletePrefix(ctx, Bucket(pool), ""); err != nil {
			return fmt.Errorf("empty the pool's bucket: %w", err)
		}
		if err := r.S3.DeleteBucket(ctx, Bucket(pool)); err != nil {
			return fmt.Errorf("delete the pool's bucket: %w", err)
		}
		if k.AccessKey != "" {
			if err := r.S3.DeleteAccessKey(ctx, k.AccessKey); err != nil && !errors.Is(err, s3.ErrNoAdmin) {
				return fmt.Errorf("delete the pool's bucket key: %w", err)
			}
		}
	}
	_ = os.Remove(r.keyFile(pool))
	return os.RemoveAll(r.poolDir(pool))
}

// Stop takes the app out of its pool's router; the pool keeps serving the
// rest. (The store marks it stopped before this is called.)
func (r *Runtime) Stop(ctx context.Context, app string) error {
	info, err := r.pool(app)
	if err != nil {
		return err
	}
	r.markDirty(info.Pool.Name)
	return r.EnsurePool(ctx, info.Pool.Name)
}

// Restart restarts the app's pool, one instance at a time.
func (r *Runtime) Restart(ctx context.Context, app string) error {
	info, err := r.pool(app)
	if err != nil {
		return err
	}
	r.markDirty(info.Pool.Name)
	return r.EnsurePool(ctx, info.Pool.Name)
}

// Remove takes the app out of its pool: out of the router and the catalog.
func (r *Runtime) Remove(ctx context.Context, app string) error {
	info, err := r.pool(app)
	if err != nil {
		return err
	}
	if err := r.unpublish(ctx, info.Pool.Name, app); err != nil {
		return err
	}
	if dir, err := r.appDir(info.Pool.Name, app); err == nil {
		_ = os.RemoveAll(dir)
	}
	r.markDirty(info.Pool.Name)
	return r.EnsurePool(ctx, info.Pool.Name)
}

// DeleteData removes the app's deployment. Its Durable Objects stay in the
// pool's bucket (under its classes' keys), as do the pool's D1, KV and R2,
// which belong to the pool, not the app.
func (r *Runtime) DeleteData(ctx context.Context, app string) (int, error) {
	info, err := r.pool(app)
	if err != nil {
		return 0, err
	}
	if err := r.unpublish(ctx, info.Pool.Name, app); err != nil {
		return 0, err
	}
	if dir, err := r.appDir(info.Pool.Name, app); err == nil {
		_ = os.RemoveAll(dir)
	}
	return 1, nil
}

// catalog is the cluster's deploy/catalog.json.
type catalog struct {
	Format      int                        `json:"format"`
	Revision    int                        `json:"revision"`
	Deployments map[string]json.RawMessage `json:"deployments"`
	Rest        map[string]json.RawMessage `json:"-"`
}

// unpublish removes the app from the catalog, as the bucket layout allows
// any tool to (a conditional write, revision + 1).
func (r *Runtime) unpublish(ctx context.Context, pool, app string) error {
	if r.S3 == nil {
		return nil
	}
	for attempt := 0; attempt < 5; attempt++ {
		res, err := r.S3.Get(ctx, Bucket(pool), "v1/deploy/catalog.json")
		if err != nil {
			return err
		}
		if res.StatusCode == http.StatusNotFound {
			res.Body.Close()
			return nil
		}
		etag := res.Header.Get("ETag")
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return err
		}
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("read the pool's catalog: HTTP %d", res.StatusCode)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(b, &raw); err != nil {
			return fmt.Errorf("the pool's catalog: %w", err)
		}
		var deps map[string]json.RawMessage
		_ = json.Unmarshal(raw["deployments"], &deps)
		if _, ok := deps[app]; !ok {
			return nil
		}
		delete(deps, app)
		var rev int
		_ = json.Unmarshal(raw["revision"], &rev)
		raw["revision"], _ = json.Marshal(rev + 1)
		raw["deployments"], _ = json.Marshal(deps)
		body, _ := json.Marshal(raw)
		err = r.S3.PutIf(ctx, Bucket(pool), "v1/deploy/catalog.json", body, etag)
		if errors.Is(err, s3.ErrPrecondition) {
			continue
		}
		return err
	}
	return fmt.Errorf("the pool's catalog kept changing")
}

// adminURL is the admin Worker on the pool's first instance.
func adminURL(pool string) string {
	return fmt.Sprintf("http://%s:%d", Instance(pool, 1), AdminPort)
}

func (r *Runtime) D1Execute(ctx context.Context, req runtime.DeployRequest, database, sql string) ([]map[string]any, error) {
	info, err := r.pool(req.App)
	if err != nil {
		return nil, err
	}
	return r.Query(ctx, info.Pool.Name, resolveDatabase(req.ProjectDir, req.Env, database), sql)
}

func (r *Runtime) D1ExecuteFile(ctx context.Context, req runtime.DeployRequest, database, path string) ([]map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return r.D1Execute(ctx, req, database, string(b))
}

// resolveDatabase turns a binding or name of the project's D1 databases
// into the database's id; anything else is taken as the id.
func resolveDatabase(project, env, database string) string {
	if project == "" {
		return database
	}
	cfg, err := wrangler.Load(project)
	if err != nil {
		return database
	}
	if cfg, err = cfg.ForEnv(env); err != nil {
		return database
	}
	for _, d := range list(cfg.Raw["d1_databases"]) {
		m, _ := d.(map[string]any)
		if str0(m["binding"]) == database || str0(m["database_name"]) == database || str0(m["database_id"]) == database {
			return firstString(m, "database_id", "database_name", "binding")
		}
	}
	return database
}

// Query runs SQL against one of the pool's D1 databases, by id, and returns
// the rows of its last statement.
func (r *Runtime) Query(ctx context.Context, pool, database, sql string) ([]map[string]any, error) {
	body, _ := json.Marshal(map[string]any{"queries": []map[string]any{{"sql": sql, "params": []any{}}}})
	u := adminURL(pool) + "/d1/" + urlPart(database) + "/query"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := r.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("the pool's admin Worker: %w", err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return nil, errors.New(e.Error)
		}
		return nil, fmt.Errorf("D1 query: HTTP %d", res.StatusCode)
	}
	var out struct {
		Results []struct {
			Columns []string `json:"columns"`
			Rows    [][]any  `json:"rows"`
		} `json:"results"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	// The rows of the last statement, as D1's exec answers: none is [].
	rows := []map[string]any{}
	if n := len(out.Results); n > 1 {
		out.Results = out.Results[n-1:]
	}
	for _, res := range out.Results {
		for _, row := range res.Rows {
			m := map[string]any{}
			for i, c := range res.Columns {
				if i < len(row) {
					m[c] = row[i]
				}
			}
			rows = append(rows, m)
		}
	}
	return rows, nil
}

func urlPart(s string) string {
	return strings.NewReplacer("%", "%25", "/", "%2F", "?", "%3F", "#", "%23", " ", "%20").Replace(s)
}

// UsageSubject is what a pool's usage token is made for (Token's argument).
func UsageSubject(pool string) string { return "pool:" + pool }

// Door sends an import or export to the app's door (see DoorModule) through
// the admin Worker.
func (r *Runtime) Door(ctx context.Context, pool, app, class, op, name, id string, body io.Reader, extra map[string]string) (int, []byte, error) {
	q := url.Values{}
	if name != "" {
		q.Set("name", name)
	} else {
		q.Set("id", id)
	}
	method := http.MethodGet
	if op == "import" || op == "query" {
		method = http.MethodPost
	}
	for k, v := range extra {
		q.Set(k, v)
	}
	u := adminURL(pool) + "/door/" + urlPart(app) + "/" + urlPart(class) + "/" + urlPart(op) + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return 0, nil, err
	}
	res, err := r.client().Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("the pool's admin Worker: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return res.StatusCode, b, err
}

// FlushMeters asks the pool's meter sink to post what it has counted, so a
// report is current. A pool that isn't running has nothing to post.
func (r *Runtime) FlushMeters(ctx context.Context, pool string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, adminURL(pool)+"/meter/flush", nil)
	if err != nil {
		return
	}
	if res, err := r.client().Do(req); err == nil {
		res.Body.Close()
	}
}
