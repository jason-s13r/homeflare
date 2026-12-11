// Package celld is the celld runtime provider. Everything that knows about
// celld (its CLI, config rules, fleet layout and unit naming) lives here.
//
// celld runs one application per fleet, so each app is its own fleet under
// <bucket>/apps/<app>, served by a homeflare-runtime@<app> unit on each node.
package celld

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// Units starts and inspects homeflare-runtime@<app> units (systemd in production).
type Units interface {
	Ensure(ctx context.Context, app string) error
	State(ctx context.Context, app string) (string, error)
	Stop(ctx context.Context, app string) error
	Restart(ctx context.Context, app string) error
	Remove(ctx context.Context, app string) error
}

type Runtime struct {
	Bin       string // celld executable
	BucketFor func(app string) string
	Units     Units
	// Buckets creates an app's fleet bucket on its first deploy when each
	// app has its own bucket. Nil with a shared bucket.
	Buckets interface {
		EnsureBucket(ctx context.Context, bucket string) error
	}
	// Store deletes a removed app's fleet data (any bucket layout).
	Store interface {
		DeletePrefix(ctx context.Context, bucket, prefix string) (int, error)
		DeleteBucket(ctx context.Context, bucket string) error
	}
	// PerAppBucket is true when each app has its own bucket, which goes
	// with the app's data.
	PerAppBucket bool
	// FeatureSet overrides what `celld --version` says celld supports
	// (tests).
	FeatureSet Features
	// Email says the platform relays send_email bindings
	// (HOMEFLARE_EMAIL=cloudflare).
	Email bool
	// Containers says runtimes have a container engine
	// (HOMEFLARE_CONTAINERS=on); DeployEnv is added to `celld deploy`'s
	// environment so it can build and save their images (CELLD_DOCKER,
	// CONTAINER_HOST).
	Containers bool
	DeployEnv  []string
	// DoorKey is the key to an app's door (package door), through which
	// the platform reads and writes its Durable Objects' storage; nil
	// deploys apps without one.
	DoorKey func(app string) string
	// DoorURL is where the platform reaches an app's runtime
	// (http://homeflare-runtime-<app>:8080 by default).
	DoorURL func(app string) string
	// Meter is where an app's wrapper posts its D1, KV and R2 counts, and
	// with what token; nil meters nothing.
	Meter func(app string) (url, token string)
	// RemoveCache removes an app's local volume (homeflare-runtime-<app>)
	// when its data is deleted; nil leaves it.
	RemoveCache func(ctx context.Context, app string) error
}

var _ runtime.Lifecycle = (*Runtime)(nil)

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

// DeleteData removes the app's fleet: its bucket when it has one of its
// own, otherwise everything under its prefix in the shared bucket.
func (r *Runtime) DeleteData(ctx context.Context, app string) (int, error) {
	if r.Store == nil {
		return 0, fmt.Errorf("no S3 client to delete the fleet data with")
	}
	loc := strings.TrimPrefix(r.BucketFor(app), "s3://")
	bucket, prefix, _ := strings.Cut(loc, "/")
	if prefix != "" {
		prefix = strings.TrimSuffix(prefix, "/") + "/"
	}
	n, err := r.Store.DeletePrefix(ctx, bucket, prefix)
	if err != nil {
		return n, err
	}
	if r.RemoveCache != nil {
		if err := r.RemoveCache(ctx, app); err != nil {
			return n, fmt.Errorf("remove the local volume: %w", err)
		}
	}
	if r.PerAppBucket && prefix == "" {
		return n, r.Store.DeleteBucket(ctx, bucket)
	}
	return n, nil
}

// bucketName is the bucket in s3://name[/prefix].
func bucketName(location string) string {
	name := strings.TrimPrefix(location, "s3://")
	if i := strings.IndexByte(name, '/'); i >= 0 {
		name = name[:i]
	}
	return name
}

var _ runtime.Runtime = (*Runtime)(nil)

var versionLine = regexp.MustCompile(`Current Version ID:\s*([0-9a-f]+)`)

// prepare copies the project into a temporary directory with the Wrangler
// config converted for celld. The caller removes the directory.
func (r *Runtime) prepare(req runtime.DeployRequest) (string, Converted, error) {
	cfg, err := wrangler.Load(req.ProjectDir)
	if err != nil {
		return "", Converted{}, err
	}
	cfg, err = cfg.ForEnv(req.Env)
	if err != nil {
		return "", Converted{}, err
	}
	conv, err := Convert(cfg, Options{
		Name: req.App, Secrets: req.Secrets, Crons: req.Crons,
		VersionID: req.VersionID, VersionTag: req.VersionTag, VersionTime: req.VersionTime,
		Vars: req.Vars, QueueConsumers: req.QueueConsumers, ContainerApps: req.Containers,
		Media:      os.Getenv("CELLD_MEDIA_URL") != "",
		Email:      r.Email,
		Containers: r.Containers,
		Features:   r.Features(),
	})
	if err != nil {
		return "", Converted{}, err
	}
	work, err := os.MkdirTemp("", "homeflare-deploy-*")
	if err != nil {
		return "", Converted{}, err
	}
	if err := CopyProject(req.ProjectDir, work); err != nil {
		os.RemoveAll(work)
		return "", Converted{}, fmt.Errorf("copy project: %w", err)
	}
	if r.DoorKey != nil {
		var meter *meterTarget
		if r.Meter != nil {
			u, t := r.Meter(req.App)
			meter = &meterTarget{App: req.App, URL: u, Token: t}
		}
		if err := addDoor(work, conv.Config, r.DoorKey(req.App), meter); err != nil {
			os.RemoveAll(work)
			return "", Converted{}, fmt.Errorf("door: %w", err)
		}
	}
	b, err := json.MarshalIndent(conv.Config, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(work, "wrangler.json"), b, 0o600)
	}
	if err != nil {
		os.RemoveAll(work)
		return "", Converted{}, err
	}
	return work, conv, nil
}

// Deploy converts the project's Wrangler config and runs `celld deploy` on a
// copy of the project with the converted wrangler.json.
func (r *Runtime) Deploy(ctx context.Context, req runtime.DeployRequest) (runtime.DeployResult, error) {
	work, conv, err := r.prepare(req)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	defer os.RemoveAll(work)

	if r.Buckets != nil {
		if err := r.Buckets.EnsureBucket(ctx, bucketName(r.BucketFor(req.App))); err != nil {
			return runtime.DeployResult{}, fmt.Errorf("fleet bucket: %w", err)
		}
	}
	cmd := exec.CommandContext(ctx, r.Bin, "deploy", work, "--bucket", r.BucketFor(req.App))
	if len(r.DeployEnv) > 0 {
		cmd.Env = append(os.Environ(), r.DeployEnv...)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return runtime.DeployResult{}, fmt.Errorf("celld deploy failed: %w\n%s", err, tail(out.String(), 40))
	}
	m := versionLine.FindStringSubmatch(out.String())
	if m == nil {
		return runtime.DeployResult{}, fmt.Errorf("celld deploy: no version ID in output\n%s", tail(out.String(), 20))
	}
	return runtime.DeployResult{RuntimeVersion: m[1], Routes: conv.Routes, Warnings: conv.Warnings}, nil
}

// D1Execute runs `celld d1 execute` against the app's fleet. celld sends the
// SQL to a running node, so the app's runtime has to be up.
func (r *Runtime) D1Execute(ctx context.Context, req runtime.DeployRequest, database, sql string) ([]map[string]any, error) {
	sql = strings.TrimSpace(sql)
	if !strings.HasSuffix(sql, ";") {
		sql += ";" // celld runs only terminated statements; D1 accepts either
	}
	return r.d1(ctx, req, database, "--command", sql)
}

// D1ExecuteFile runs a .sql file (`wrangler d1 execute --file --remote`).
func (r *Runtime) D1ExecuteFile(ctx context.Context, req runtime.DeployRequest, database, path string) ([]map[string]any, error) {
	return r.d1(ctx, req, database, "--file", path)
}

func (r *Runtime) d1(ctx context.Context, req runtime.DeployRequest, database, flag, value string) ([]map[string]any, error) {
	work, _, err := r.prepare(req)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	// Right after a first deploy the app's runtime may still be starting
	// (e.g. `wrangler deploy && wrangler d1 migrations apply --remote`), so
	// wait for a node rather than failing at once.
	var stdout, stderr bytes.Buffer
	deadline := time.Now().Add(90 * time.Second)
	for {
		stdout.Reset()
		stderr.Reset()
		cmd := exec.CommandContext(ctx, r.Bin, "d1", "execute", database, flag, value, "--json", work, "--bucket", r.BucketFor(req.App))
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err == nil {
			break
		}
		msg := d1Error(stderr.String(), err)
		if !strings.Contains(msg, "no node leases") || time.Now().After(deadline) {
			return nil, fmt.Errorf("%s", msg)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	rows := []map[string]any{}
	dec := json.NewDecoder(&stdout)
	dec.UseNumber() // keep large integers exact
	for dec.More() {
		var row map[string]any
		if err := dec.Decode(&row); err != nil {
			return nil, fmt.Errorf("celld d1 execute: unexpected output: %w", err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// d1Error picks celld's "Error: ..." line out of its stderr (which also has a
// backtrace).
func d1Error(stderr string, err error) string {
	for _, line := range strings.Split(stderr, "\n") {
		if msg, ok := strings.CutPrefix(strings.TrimSpace(line), "Error: "); ok {
			return msg
		}
	}
	if s := strings.TrimSpace(tail(stderr, 5)); s != "" {
		return s
	}
	return err.Error()
}

func (r *Runtime) Ensure(ctx context.Context, app string) error {
	if r.Units == nil {
		return nil
	}
	return r.Units.Ensure(ctx, app)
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

// CopyProject copies src to dst, skipping wrangler configs (replaced by the
// converted one) and local state/dependency directories that celld rebuilds.
func CopyProject(src, dst string) error {
	skipDirs := map[string]bool{".celld": true, ".git": true, ".wrangler": true}
	skipFiles := map[string]bool{}
	for _, f := range wrangler.ConfigFiles {
		skipFiles[f] = true
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if filepath.Dir(rel) == "." && skipFiles[d.Name()] {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // don't follow links out of the project
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
}

func tail(s string, lines int) string {
	parts := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}
