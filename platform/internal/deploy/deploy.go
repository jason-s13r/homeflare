// Package deploy runs deployments: it stores each uploaded build, applies the
// app's secrets, hands the project to the runtime, records the result and
// makes sure the app's runtime is running. Secret changes and rollbacks are
// redeploys of a stored build.
package deploy

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jason-s13r/homeflare/platform/internal/safepath"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/secrets"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// MaxUpload caps a project upload (compressed).
const MaxUpload = 200 << 20

// Reserved app names: hostnames the platform itself uses.
var Reserved = map[string]bool{"api": true, "dash": true, "registry": true, "mcp": true, "r2": true}

var (
	ErrInvalidName = errors.New("invalid or reserved app name (1-45 lowercase letters, digits or inner hyphens; api, dash and registry are reserved)")
	ErrNotFound    = errors.New("not found")
)

// UserError wraps a failure caused by the project or request rather than the platform.
type UserError struct{ Err error }

func (e UserError) Error() string { return e.Err.Error() }
func (e UserError) Unwrap() error { return e.Err }

type Service struct {
	Store    *store.Store
	Runtime  runtime.Runtime
	Cipher   *secrets.Cipher
	BuildDir string        // stored uploads: <BuildDir>/<app>/<build>.tar.gz
	Edge     *edge.Service // optional: adds custom domains from routes
	// NewAppRuntime is where a new Worker runs unless told otherwise
	// (HOMEFLARE_NEW_APP_RUNTIME): see Place.
	NewAppRuntime string
	// Pools, when set, updates a pool an app leaves.
	Pools PoolReconciler
	Log   *slog.Logger
	Now   func() time.Time

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// Result is a recorded deployment plus what the runtime reported.
type Result struct {
	Deployment store.Deployment
	App        store.App
	Routes     []wrangler.Route
	Warnings   []string
	// StartErr is set if the deployment succeeded but starting the runtime didn't.
	StartErr error
}

// lock serialises deployments per app.
func (s *Service) lock(app string) func() {
	s.mu.Lock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	l, ok := s.locks[app]
	if !ok {
		l = &sync.Mutex{}
		s.locks[app] = l
	}
	s.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func ValidApp(app string) error {
	if !wrangler.ValidName(app) || Reserved[app] {
		return fmt.Errorf("%w: %q", ErrInvalidName, app)
	}
	return nil
}

// Upload stores a gzipped project tarball as a new build and deploys it.
func (s *Service) Upload(ctx context.Context, app, env string, body io.Reader) (Result, error) {
	if err := ValidApp(app); err != nil {
		return Result{}, UserError{err}
	}
	unlock := s.lock(app)
	defer unlock()

	build := auth.NewID()
	path, err := s.buildPath(app, build)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Result{}, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Result{}, err
	}
	_, err = io.Copy(f, io.LimitReader(body, MaxUpload+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return Result{}, UserError{fmt.Errorf("upload: %w", err)}
	}
	if fi, _ := os.Stat(path); fi != nil && fi.Size() > MaxUpload {
		os.Remove(path)
		return Result{}, UserError{fmt.Errorf("upload is larger than %d MB", MaxUpload>>20)}
	}
	res, err := s.run(ctx, app, build, env, "upload")
	if err != nil {
		os.Remove(path) // a build that never deployed isn't kept
	}
	return res, err
}

// Redeploy deploys the build behind an existing deployment again, with the
// app's current secrets. An empty from means the current deployment.
func (s *Service) Redeploy(ctx context.Context, app, from, source string) (Result, error) {
	unlock := s.lock(app)
	defer unlock()
	var dep store.Deployment
	found := false
	s.Store.View(func(st store.State) {
		a := st.FindApp(app)
		if a == nil {
			return
		}
		if from == "" {
			dep, found = a.Current()
			return
		}
		for _, d := range a.Deployments {
			if d.ID == from {
				dep, found = d, true
			}
		}
	})
	if !found {
		return Result{}, fmt.Errorf("deployment %w", ErrNotFound)
	}
	return s.run(ctx, app, dep.Build, dep.Env, source)
}

type versionAnnotationsKey struct{}

// VersionAnnotations are a new version's tag and message (Wrangler's --tag
// and --message), as Cloudflare keeps them.
type VersionAnnotations struct {
	Tag     string
	Message string
}

// WithVersionAnnotations gives the deployment made under ctx a tag and
// message.
func WithVersionAnnotations(ctx context.Context, a VersionAnnotations) context.Context {
	return context.WithValue(ctx, versionAnnotationsKey{}, a)
}

// ErrArchived refuses deploys to an archived Worker.
var ErrArchived = errors.New("the Worker is archived: unarchive it to deploy")

func (s *Service) run(ctx context.Context, app, build, env, source string) (Result, error) {
	archived := false
	s.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			archived = a.Archived
		}
	})
	if archived {
		return Result{}, UserError{ErrArchived}
	}
	dir, err := os.MkdirTemp("", "homeflare-build-*")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	if !safepath.Name(app) || !safepath.Name(build) {
		return Result{}, fmt.Errorf("Worker %q or build %q can't be part of a file path", app, build)
	}
	path, err := s.buildPath(app, build)
	if err != nil {
		return Result{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Result{}, fmt.Errorf("build %s: %w", build, err)
	}
	err = extractTarGz(f, dir)
	f.Close()
	if err != nil {
		return Result{}, UserError{fmt.Errorf("upload: %w", err)}
	}

	secretValues, err := s.decryptSecrets(app)
	if err != nil {
		return Result{}, err
	}
	var crons *[]string
	var vars map[string]any
	var consumers, containers []map[string]any
	s.Store.View(func(st store.State) {
		containers = st.ContainerEntries(app)
		if a := st.FindApp(app); a != nil {
			crons = a.Crons
			vars = varValues(a.Vars)
		}
		consumers = st.QueueConsumers(app)
	})
	id := auth.NewID()
	annotations, _ := ctx.Value(versionAnnotationsKey{}).(VersionAnnotations)
	now := s.Now()
	out, err := s.Runtime.Deploy(ctx, runtime.DeployRequest{
		App: app, ProjectDir: dir, Env: env, Secrets: secretValues, Crons: crons, Vars: vars,
		VersionID: id, VersionTag: annotations.Tag, VersionTime: now,
		QueueConsumers: consumers, Containers: containers,
	})
	if err != nil {
		return Result{}, UserError{err}
	}

	dep := store.Deployment{
		ID: id, Build: build, RuntimeVersion: out.RuntimeVersion, CreatedOn: now,
		Env: env, Source: source, Warnings: out.Warnings,
		Tag: annotations.Tag, Message: annotations.Message,
	}
	var saved store.App
	err = s.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil {
			st.Apps = append(st.Apps, store.App{Name: app, CreatedOn: now})
			a = &st.Apps[len(st.Apps)-1]
		}
		a.ModifiedOn = now
		a.Deployments = append(a.Deployments, dep)
		saved = *a
		return nil
	})
	if err != nil {
		return Result{}, fmt.Errorf("record deployment: %w", err)
	}
	res := Result{Deployment: dep, App: saved, Routes: out.Routes, Warnings: out.Warnings}
	if saved.Stopped {
		res.Warnings = append(res.Warnings, "The Worker is stopped: start it to serve this version.")
	} else if err := s.Runtime.Ensure(ctx, app); err != nil {
		s.Log.Error("start runtime", "app", app, "err", err)
		res.StartErr = err
	}
	if s.Edge != nil && len(out.Routes) > 0 {
		res.Warnings = append(res.Warnings, s.Edge.FromRoutes(ctx, app, out.Routes)...)
	} else if s.Edge != nil && saved.Runtime == store.PoolRuntime && len(saved.Deployments) == 1 {
		// A pool Worker's default domain is an edge rule (the wildcard
		// assumes celld's runtime container): its first deploy adds it.
		s.Edge.Apply(ctx)
	}
	return res, nil
}

// UploadDir stores a prepared project directory as a new build and deploys
// it. after runs in the same state update once the deployment is recorded.
func (s *Service) UploadDir(ctx context.Context, app, dir, source string, after func(*store.State, *store.App)) (Result, error) {
	if err := ValidApp(app); err != nil {
		return Result{}, UserError{err}
	}
	unlock := s.lock(app)
	defer unlock()
	build := auth.NewID()
	path, err := s.buildPath(app, build)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Result{}, err
	}
	if err := writeTarGz(dir, path); err != nil {
		os.Remove(path)
		return Result{}, err
	}
	res, err := s.run(ctx, app, build, "", source)
	if err != nil {
		os.Remove(path)
		return res, err
	}
	if after != nil {
		err = s.Store.Update(func(st *store.State) error {
			if a := st.FindApp(app); a != nil {
				after(st, a)
				res.App = *a
			}
			return nil
		})
	}
	return res, err
}

// SetCrons replaces the app's cron triggers and redeploys its current build.
func (s *Service) SetCrons(ctx context.Context, app string, crons []string) error {
	err := s.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil {
			return fmt.Errorf("app %w", ErrNotFound)
		}
		a.Crons = &crons
		return nil
	})
	if err != nil {
		return err
	}
	_, err = s.Redeploy(ctx, app, "", "schedules")
	return err
}

// D1Execute runs SQL against a D1 database declared by the app's current
// deployment.
func (s *Service) D1Execute(ctx context.Context, app, database, sql string) ([]map[string]any, error) {
	return s.d1(ctx, app, func(req runtime.DeployRequest) ([]map[string]any, error) {
		return s.Runtime.D1Execute(ctx, req, database, sql)
	})
}

// D1ExecuteFile runs a .sql file against a D1 database (imports).
func (s *Service) D1ExecuteFile(ctx context.Context, app, database, path string) ([]map[string]any, error) {
	files, ok := s.Runtime.(runtime.D1Files)
	if !ok {
		return nil, UserError{errors.New("this runtime can't import SQL files")}
	}
	return s.d1(ctx, app, func(req runtime.DeployRequest) ([]map[string]any, error) {
		return files.D1ExecuteFile(ctx, req, database, path)
	})
}

func (s *Service) d1(ctx context.Context, app string, run func(runtime.DeployRequest) ([]map[string]any, error)) ([]map[string]any, error) {
	var dep store.Deployment
	found := false
	s.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			dep, found = a.Current()
		}
	})
	if !found {
		return nil, UserError{fmt.Errorf("the Worker %q that uses this database isn't deployed", app)}
	}
	dir, err := os.MkdirTemp("", "homeflare-d1-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path, err := s.buildPath(app, dep.Build)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	err = extractTarGz(f, dir)
	f.Close()
	if err != nil {
		return nil, err
	}
	rows, err := run(runtime.DeployRequest{App: app, ProjectDir: dir, Env: dep.Env, VersionID: dep.ID})
	if err != nil {
		return nil, UserError{err}
	}
	return rows, nil
}

func (s *Service) decryptSecrets(app string) (map[string]string, error) {
	var sealed map[string]store.Secret
	s.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			sealed = a.Secrets
		}
	})
	out := make(map[string]string, len(sealed))
	for name, sec := range sealed {
		v, err := s.Cipher.Open(app, name, sec.Ciphertext)
		if err != nil {
			return nil, fmt.Errorf("secret %q: %w", name, err)
		}
		out[name] = v
	}
	return out, nil
}

// SecretInfo is a secret as the API shows it (never the value).
type SecretInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

func (s *Service) ListSecrets(app string) ([]SecretInfo, bool) {
	var out []SecretInfo
	exists := false
	s.Store.View(func(st store.State) {
		a := st.FindApp(app)
		if a == nil {
			return
		}
		exists = true
		for name := range a.Secrets {
			out = append(out, SecretInfo{Name: name, Type: "secret_text"})
		}
	})
	sortSecrets(out)
	return out, exists
}

// PutSecret stores a secret and, if the app is deployed, redeploys it so the
// value takes effect (Cloudflare applies secrets immediately too).
func (s *Service) PutSecret(ctx context.Context, app, name, value string) (*Result, error) {
	if err := ValidApp(app); err != nil {
		return nil, UserError{err}
	}
	if !validSecretName(name) {
		return nil, UserError{fmt.Errorf("invalid secret name %q", name)}
	}
	sealed := s.Cipher.Seal(app, name, value)
	return s.changeSecrets(ctx, app, func(a *store.App) error {
		if _, clash := a.Vars[name]; clash {
			return UserError{fmt.Errorf("%q is already a variable; delete the variable first", name)}
		}
		if a.Secrets == nil {
			a.Secrets = map[string]store.Secret{}
		}
		a.Secrets[name] = store.Secret{Ciphertext: sealed, ModifiedOn: s.Now()}
		return nil
	})
}

func (s *Service) DeleteSecret(ctx context.Context, app, name string) (*Result, error) {
	return s.changeSecrets(ctx, app, func(a *store.App) error {
		if _, ok := a.Secrets[name]; !ok {
			return fmt.Errorf("secret %w", ErrNotFound)
		}
		delete(a.Secrets, name)
		return nil
	})
}

// varValues turns the app's vars into what the runtime gets: text as is,
// JSON as JSON text (celld vars are strings).
func varValues(vars map[string]store.Var) map[string]any {
	if len(vars) == 0 {
		return nil
	}
	out := make(map[string]any, len(vars))
	for k, v := range vars {
		if v.Type == "json" {
			out[k] = string(v.JSON)
		} else {
			out[k] = v.Text
		}
	}
	return out
}

// VarInfo is a variable as the API shows it.
type VarInfo struct {
	Name  string          `json:"name"`
	Type  string          `json:"type"` // plain_text | json
	Text  string          `json:"text,omitempty"`
	JSON  json.RawMessage `json:"json,omitempty"`
	Value string          `json:"value"` // text, or the JSON as text
}

func ListVars(a store.App) []VarInfo {
	out := []VarInfo{}
	for name, v := range a.Vars {
		vi := VarInfo{Name: name, Type: v.Type, Text: v.Text, JSON: v.JSON, Value: v.Text}
		if v.Type == "json" {
			vi.Value = string(v.JSON)
		}
		out = append(out, vi)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// PutVar sets a variable on the app. Variables apply to every deployment
// (like secrets), so setting one redeploys the current build.
func (s *Service) PutVar(ctx context.Context, app, name string, v store.Var) (*Result, error) {
	if err := ValidApp(app); err != nil {
		return nil, UserError{err}
	}
	if !validSecretName(name) {
		return nil, UserError{fmt.Errorf("invalid variable name %q (letters, digits and _; not starting with a digit)", name)}
	}
	switch v.Type {
	case "plain_text":
		v.JSON = nil
	case "json":
		var anyv any
		if err := json.Unmarshal(v.JSON, &anyv); err != nil {
			return nil, UserError{fmt.Errorf("variable %q: invalid JSON: %v", name, err)}
		}
		compact, _ := json.Marshal(anyv)
		v.JSON, v.Text = compact, ""
	default:
		return nil, UserError{fmt.Errorf("variable type must be plain_text or json")}
	}
	return s.changeApp(ctx, app, "vars", func(a *store.App) error {
		if _, clash := a.Secrets[name]; clash {
			return UserError{fmt.Errorf("%q is already a secret; delete the secret first", name)}
		}
		if a.Vars == nil {
			a.Vars = map[string]store.Var{}
		}
		a.Vars[name] = v
		return nil
	})
}

func (s *Service) DeleteVar(ctx context.Context, app, name string) (*Result, error) {
	return s.changeApp(ctx, app, "vars", func(a *store.App) error {
		if _, ok := a.Vars[name]; !ok {
			return fmt.Errorf("variable %w", ErrNotFound)
		}
		delete(a.Vars, name)
		return nil
	})
}

func (s *Service) changeSecrets(ctx context.Context, app string, change func(*store.App) error) (*Result, error) {
	return s.changeApp(ctx, app, "secrets", change)
}

// changeApp applies a settings change and, if the app is deployed,
// redeploys its current build so the change takes effect.
func (s *Service) changeApp(ctx context.Context, app, source string, change func(*store.App) error) (*Result, error) {
	deployed := false
	err := s.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil {
			// Like `wrangler secret put` before the first deploy: keep it for later.
			st.Apps = append(st.Apps, store.App{Name: app, CreatedOn: s.Now(), ModifiedOn: s.Now()})
			a = &st.Apps[len(st.Apps)-1]
		}
		if err := change(a); err != nil {
			return err
		}
		_, deployed = a.Current()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !deployed {
		return nil, nil
	}
	res, err := s.Redeploy(ctx, app, "", source)
	if err != nil {
		return nil, fmt.Errorf("saved, but redeploying failed: %w", err)
	}
	return &res, nil
}

// buildPath is where a build's archive is kept, if the app's name and the
// build's id are safe as path elements (both are checked when made, too).
func (s *Service) buildPath(app, build string) (string, error) {
	return safepath.Join(s.BuildDir, app, build+".tar.gz")
}

func validSecretName(n string) bool {
	if n == "" || len(n) > 256 {
		return false
	}
	for i, r := range n {
		ok := r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (i > 0 && r >= '0' && r <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func sortSecrets(s []SecretInfo) {
	sort.Slice(s, func(i, j int) bool { return s[i].Name < s[j].Name })
}

// writeTarGz packs the regular files under dir into a gzipped tarball.
func writeTarGz(dir, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: filepath.ToSlash(rel), Mode: 0o644, Size: info.Size(), Typeflag: tar.TypeReg, ModTime: info.ModTime()}); err != nil {
			return err
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, src)
		src.Close()
		return err
	})
	for _, c := range []io.Closer{tw, gz, f} {
		if cerr := c.Close(); err == nil {
			err = cerr
		}
	}
	return err
}

// extractTarGz unpacks regular files and directories into dir, rejecting
// absolute paths and ".." escapes, and skipping links and devices.
func extractTarGz(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(hdr.Name)
		if name == "." {
			continue
		}
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe path %q", hdr.Name)
		}
		target := filepath.Join(dir, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
	}
}
