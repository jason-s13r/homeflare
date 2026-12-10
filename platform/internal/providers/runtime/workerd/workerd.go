// Package workerd is the workerd runtime provider: an app's Worker served by
// `workerd serve` from its Wrangler project, one instance per app.
//
// Each app's project lives under the platform's data directory
// (<Root>/<app>/current), which the runtime container mounts read-only. The
// unit is the same homeflare-runtime@<app> as celld's, on its own template
// (homeflare-workerd@.container), so the edge, the network and the
// container name don't change. workerd keeps the app's Durable Objects, D1,
// KV and R2 in the runtime's own volume (homeflare-workerd-<app>), not in
// the fleet bucket, so an app moved between runtimes starts with empty
// storage, and its celld data stays where it was.
package workerd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime/celld"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// Template is workerd's Quadlet template.
const Template = "homeflare-workerd@.container"

// Runtime deploys apps to workerd.
type Runtime struct {
	// Units starts and stops homeflare-runtime@<app> (linked to Template).
	Units celld.Units
	// Root holds each app's project: <Root>/<app>/current.
	Root string
	// RemoveState removes the app's workerd state (its volume). Optional.
	RemoveState func(ctx context.Context, app string) error

	mu sync.Mutex
	// restart are apps deployed while their runtime may be running:
	// workerd reads its project once, at start.
	restart map[string]bool
}

var (
	_ runtime.Runtime   = (*Runtime)(nil)
	_ runtime.Lifecycle = (*Runtime)(nil)
)

// accepted are the top-level keys `workerd serve --experimental` takes.
var accepted = map[string]bool{
	"$schema": true, "name": true, "main": true, "no_bundle": true,
	"compatibility_date": true, "compatibility_flags": true, "vars": true,
	"durable_objects": true, "exports": true, "migrations": true,
	"kv_namespaces": true, "r2_buckets": true, "triggers": true, "queues": true,
	"workflows": true, "d1_databases": true, "ratelimits": true, "assets": true,
}

// missing are keys celld takes that workerd doesn't (yet).
var missing = map[string]string{
	"services":       "Service bindings",
	"worker_loaders": "Worker Loaders",
	"define":         "define",
	"rules":          "module rules",
	"containers":     "Containers",
	"send_email":     "Email Sending",
	"media":          "Media Transformations",
}

// Convert turns the Wrangler config into one workerd accepts.
func Convert(cfg wrangler.Config, req runtime.DeployRequest) (celld.Converted, error) {
	var bad []string
	for k := range cfg.Raw {
		if what, ok := missing[k]; ok {
			bad = append(bad, fmt.Sprintf("%q (%s: not supported on the workerd runtime yet)", k, what))
		}
	}
	if len(req.Containers) > 0 {
		bad = append(bad, "container applications (not supported on the workerd runtime yet)")
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return celld.Converted{}, fmt.Errorf("unsupported config: %s", strings.Join(bad, ", "))
	}
	conv, err := celld.Convert(cfg, celld.Options{
		Name: req.App, Secrets: req.Secrets, Crons: req.Crons,
		VersionID: req.VersionID, VersionTag: req.VersionTag, VersionTime: req.VersionTime,
		Vars: req.Vars, QueueConsumers: req.QueueConsumers,
		Features: celld.Features{"ratelimits": true},
		JSONVars: true,
	})
	if err != nil {
		return celld.Converted{}, err
	}
	for k := range conv.Config {
		if !accepted[k] {
			return celld.Converted{}, fmt.Errorf("unsupported config: %q (not supported on the workerd runtime)", k)
		}
	}
	if err := durableObjects(conv.Config, req.App); err != nil {
		return celld.Converted{}, err
	}
	return conv, nil
}

// durableObjects keeps each binding's name and class: workerd takes only
// those, and serves only the app's own classes.
func durableObjects(config map[string]any, app string) error {
	do, ok := config["durable_objects"].(map[string]any)
	if !ok {
		return nil
	}
	list, _ := do["bindings"].([]any)
	out := make([]any, 0, len(list))
	for _, b := range list {
		m, ok := b.(map[string]any)
		if !ok {
			return fmt.Errorf("durable_objects.bindings: not an object")
		}
		if s, _ := m["script_name"].(string); s != "" && s != app {
			return fmt.Errorf("durable_objects: %q is another Worker's class (script_name %q), which the workerd runtime can't bind", m["class_name"], s)
		}
		out = append(out, map[string]any{"name": m["name"], "class_name": m["class_name"]})
	}
	config["durable_objects"] = map[string]any{"bindings": out}
	return nil
}

// Dir is the app's project directory under Root.
func (r *Runtime) Dir(app string) string { return filepath.Join(r.Root, app, "current") }

// Deploy writes the converted project to <Root>/<app>/current. The runtime
// serves it from its next start, which Ensure brings about.
func (r *Runtime) Deploy(ctx context.Context, req runtime.DeployRequest) (runtime.DeployResult, error) {
	cfg, err := wrangler.Load(req.ProjectDir)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	cfg, err = cfg.ForEnv(req.Env)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	conv, err := Convert(cfg, req)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	base := filepath.Join(r.Root, req.App)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return runtime.DeployResult{}, err
	}
	next, err := os.MkdirTemp(base, "next-*")
	if err != nil {
		return runtime.DeployResult{}, err
	}
	defer os.RemoveAll(next) // gone once renamed
	if err := celld.CopyProject(req.ProjectDir, next); err != nil {
		return runtime.DeployResult{}, fmt.Errorf("copy project: %w", err)
	}
	b, err := json.MarshalIndent(conv.Config, "", "  ")
	if err != nil {
		return runtime.DeployResult{}, err
	}
	// It holds the app's secrets (as vars).
	if err := os.WriteFile(filepath.Join(next, "wrangler.json"), b, 0o600); err != nil {
		return runtime.DeployResult{}, err
	}
	if err := os.Chmod(next, 0o755); err != nil {
		return runtime.DeployResult{}, err
	}
	// Swap it in. A running runtime keeps the directory it mounted until it
	// restarts.
	cur := r.Dir(req.App)
	old := filepath.Join(base, "previous")
	_ = os.RemoveAll(old)
	if err := os.Rename(cur, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return runtime.DeployResult{}, err
	}
	if err := os.Rename(next, cur); err != nil {
		return runtime.DeployResult{}, err
	}
	_ = os.RemoveAll(old)

	r.mu.Lock()
	if r.restart == nil {
		r.restart = map[string]bool{}
	}
	r.restart[req.App] = true
	r.mu.Unlock()

	version := req.VersionID
	if version == "" {
		version = "workerd"
	}
	return runtime.DeployResult{RuntimeVersion: version, Routes: conv.Routes, Warnings: conv.Warnings}, nil
}

// Ensure starts the app's runtime, or restarts it after a deploy.
func (r *Runtime) Ensure(ctx context.Context, app string) error {
	if r.Units == nil {
		return nil
	}
	if _, err := os.Stat(r.Dir(app)); err != nil {
		return fmt.Errorf("the app has no workerd deployment yet: deploy it again")
	}
	if err := r.Units.Ensure(ctx, app); err != nil {
		return err
	}
	r.mu.Lock()
	restart := r.restart[app]
	delete(r.restart, app)
	r.mu.Unlock()
	if restart {
		return r.Units.Restart(ctx, app)
	}
	return nil
}

func (r *Runtime) Status(ctx context.Context, app string) (runtime.AppStatus, error) {
	st := runtime.AppStatus{App: app, State: "unknown"}
	if r.Units == nil {
		return st, nil
	}
	state, err := r.Units.State(ctx, app)
	if err != nil {
		return st, err
	}
	st.State = state
	st.Active = state == "active"
	return st, nil
}

// ErrUnsupported is what operations workerd can't do yet return.
var ErrUnsupported = errors.New("not supported on the workerd runtime yet")

func (r *Runtime) D1Execute(ctx context.Context, req runtime.DeployRequest, database, sql string) ([]map[string]any, error) {
	return nil, fmt.Errorf("D1 queries from outside the Worker: %w", ErrUnsupported)
}

func (r *Runtime) Stop(ctx context.Context, app string) error {
	if r.Units == nil {
		return nil
	}
	return r.Units.Stop(ctx, app)
}

func (r *Runtime) Restart(ctx context.Context, app string) error {
	if r.Units == nil {
		return nil
	}
	return r.Units.Restart(ctx, app)
}

func (r *Runtime) Remove(ctx context.Context, app string) error {
	if r.Units == nil {
		return nil
	}
	return r.Units.Remove(ctx, app)
}

// DeleteData removes the app's project and its workerd state.
func (r *Runtime) DeleteData(ctx context.Context, app string) (int, error) {
	if err := os.RemoveAll(filepath.Join(r.Root, app)); err != nil {
		return 0, err
	}
	if r.RemoveState != nil {
		if err := r.RemoveState(ctx, app); err != nil {
			return 0, err
		}
	}
	return 1, nil
}
