// Package convert turns a celld Worker (a celld pool of one) into a workerd
// pool of its own, with its data: the pool keeps the Worker's name and
// account ID, so deploys under that ID go on working.
//
// The job: stop the celld runtime (its requests fail until the pool serves),
// export every object from the fleet bucket with `celld cell export`, deploy
// the Worker into the new pool, start it, copy R2 objects, then import D1
// databases, KV namespaces and Durable Objects with migrate-celld.mjs in a
// one-off builder container (Node reads the objects' V8-serialized values).
// If a step fails the Worker goes back to celld; the fleet bucket is only
// read, so it still holds everything.
package convert

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/builds"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/providers/s3"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

//go:embed migrate-celld.mjs
var migrateJS []byte

// Job is one conversion, as the Dashboard shows it.
type Job struct {
	App     string    `json:"app"`
	State   string    `json:"state"` // running, done, failed (back on celld)
	Step    string    `json:"step"`
	Log     []string  `json:"log"`
	Error   string    `json:"error,omitempty"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`

	// What a restart needs to undo a conversion it interrupted, saved with
	// the job: whether the Worker was moved into its pool, whether it was
	// stopped before, and its export folder.
	Moved      bool   `json:"moved,omitempty"`
	WasStopped bool   `json:"was_stopped,omitempty"`
	Export     string `json:"export,omitempty"`
}

// Runner runs a one-off container to its end (podman.Client).
type Runner interface {
	RunOnce(ctx context.Context, s podman.RunSpec) (int, error)
}

// Service runs conversions, one per Worker at a time.
type Service struct {
	Store  *store.Store
	Deploy *deploy.Service
	// CelldBin and BucketFor export the fleet (celld's CLI, which reads
	// S3_ENDPOINT and the AWS_* credentials from the environment).
	CelldBin  string
	BucketFor func(app string) string
	// Celld and Pool storage: the celld runtime takes the app, the pools
	// take the pool. S3 reads the fleet bucket.
	CelldR2, PoolR2 runtime.Storage
	S3              *s3.Client
	// The import's container: the builder image (Node), on the volume
	// mounted at Dir in both containers, on the network that reaches the
	// platform at APIURL.
	Podman  Runner
	Image   string
	Volume  string
	Dir     string
	Network string
	APIURL  string
	Now     func() time.Time
	Log     *slog.Logger

	mu   sync.Mutex
	jobs map[string]*Job
}

// Get is the app's latest conversion, if any.
func (s *Service) Get(app string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[app]
	if !ok {
		return Job{}, false
	}
	c := *j
	c.Log = append([]string(nil), j.Log...)
	return c, true
}

// StartJSON and GetJSON serve the API (api.Converter).
func (s *Service) StartJSON(app string) (any, error) { return s.Start(app) }
func (s *Service) GetJSON(app string) (any, bool)    { return s.Get(app) }

// Start begins converting app, which must be a deployed celld Worker.
func (s *Service) Start(app string) (Job, error) {
	var a store.App
	found := false
	s.Store.View(func(st store.State) {
		if x := st.FindApp(app); x != nil {
			a, found = *x, true
		}
	})
	switch {
	case !found:
		return Job{}, fmt.Errorf("no Worker %s", app)
	case a.Runtime == store.PoolRuntime:
		return Job{}, deploy.UserError{Err: fmt.Errorf("%s is in the workerd pool %s already", app, a.Pool)}
	case len(a.Deployments) == 0:
		return Job{}, deploy.UserError{Err: fmt.Errorf("%s isn't deployed: deploy it into a pool instead", app)}
	}
	s.mu.Lock()
	if s.jobs == nil {
		s.jobs = map[string]*Job{}
	}
	if j := s.jobs[app]; j != nil && j.State == "running" {
		s.mu.Unlock()
		return Job{}, deploy.UserError{Err: fmt.Errorf("%s is being converted already", app)}
	}
	j := &Job{App: app, State: "running", Started: s.now(), WasStopped: a.Stopped}
	s.jobs[app] = j
	s.saveLocked(j)
	s.mu.Unlock()
	go s.run(j)
	c, _ := s.Get(app)
	return c, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) step(j *Job, text string) {
	s.mu.Lock()
	j.Step = text
	j.Log = append(j.Log, text)
	s.saveLocked(j)
	s.mu.Unlock()
	if s.Log != nil {
		s.Log.Info("convert", "app", j.App, "step", text)
	}
}

// progress replaces the current step's text while it runs (the log keeps
// the step as it began).
func (s *Service) progress(j *Job, text string) {
	s.mu.Lock()
	j.Step = text
	s.mu.Unlock()
}

func (s *Service) note(j *Job, text string) {
	s.mu.Lock()
	j.Log = append(j.Log, "  "+text)
	s.saveLocked(j)
	s.mu.Unlock()
}

// set changes the job's saved fields.
func (s *Service) set(j *Job, f func(*Job)) {
	s.mu.Lock()
	f(j)
	s.saveLocked(j)
	s.mu.Unlock()
}

// jobFile is where a Worker's latest conversion is saved, so a platform
// restart can finish (undo) one it interrupted.
func (s *Service) jobFile(app string) string {
	return filepath.Join(s.Dir, "convert", app+".job.json")
}

func (s *Service) saveLocked(j *Job) {
	b, err := json.Marshal(j)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(s.jobFile(j.App)), 0o755)
	}
	if err == nil {
		tmp := s.jobFile(j.App) + ".tmp"
		if err = os.WriteFile(tmp, b, 0o644); err == nil {
			err = os.Rename(tmp, s.jobFile(j.App))
		}
	}
	if err != nil && s.Log != nil {
		s.Log.Warn("save a conversion", "app", j.App, "err", err)
	}
}

// Recover loads the saved conversions at startup. One still running was
// cut off by a restart: it's undone as a failed conversion would be (back
// to celld, started again unless it was stopped).
func (s *Service) Recover(ctx context.Context) {
	files, _ := filepath.Glob(filepath.Join(s.Dir, "convert", "*.job.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		var j Job
		if err == nil {
			err = json.Unmarshal(b, &j)
		}
		if err != nil || j.App == "" {
			continue
		}
		s.mu.Lock()
		if s.jobs == nil {
			s.jobs = map[string]*Job{}
		}
		s.jobs[j.App] = &j
		s.mu.Unlock()
		if j.State == "running" {
			s.step(&j, "Homeflare restarted during the conversion")
			s.finish(&j, s.undo(ctx, &j, errors.New("interrupted by a platform restart")))
		}
	}
}

func (s *Service) finish(j *Job, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.saveLocked(j)
	j.Ended = s.now()
	if err != nil {
		j.State, j.Error = "failed", err.Error()
		j.Log = append(j.Log, "Failed: "+err.Error())
		return
	}
	j.State, j.Step = "done", "Done"
	j.Log = append(j.Log, "Done")
}

func (s *Service) run(j *Job) {
	ctx := context.Background()
	err := s.convert(ctx, j)
	if err != nil {
		err = s.undo(ctx, j, err)
	} else {
		s.removeExports(j.App)
	}
	s.finish(j, err)
}

// undo puts a Worker whose conversion failed back on celld, its fleet
// bucket unchanged, and starts it unless it was stopped. The export stays
// for a look at what failed; the next successful conversion removes it.
func (s *Service) undo(ctx context.Context, j *Job, err error) error {
	if j.Moved {
		s.step(j, "Moving "+j.App+" back to celld (its fleet bucket is unchanged)")
		if rerr := s.Deploy.UndoConvert(ctx, j.App); rerr != nil {
			err = errors.Join(err, fmt.Errorf("move back to celld: %w", rerr))
		} else {
			s.set(j, func(j *Job) { j.Moved = false })
		}
	}
	if !j.WasStopped {
		if serr := s.Deploy.Start(ctx, j.App); serr != nil {
			err = errors.Join(err, fmt.Errorf("start it again: %w", serr))
		}
	}
	return err
}

// removeExports deletes the app's export folders, this conversion's and
// any a failed one left: once in the pool, its data lives there.
func (s *Service) removeExports(app string) {
	dirs, _ := filepath.Glob(filepath.Join(s.Dir, "convert", app+"-"+strings.Repeat("[0-9]", 14)))
	for _, d := range dirs {
		if err := os.RemoveAll(d); err != nil && s.Log != nil {
			s.Log.Warn("remove a conversion's export", "dir", d, "err", err)
		}
	}
}

func (s *Service) convert(ctx context.Context, j *Job) error {
	app := j.App
	bucket := s.BucketFor(app)
	var r2s []string
	s.Store.View(func(st store.State) {
		for _, b := range st.R2 {
			if b.App == app && b.Pool == "" {
				r2s = append(r2s, b.Name)
			}
		}
	})

	s.step(j, "Stopping "+app+"'s celld runtime (requests fail until the pool serves)")
	if err := s.Deploy.Stop(ctx, app); err != nil {
		return fmt.Errorf("stop: %w", err)
	}

	dir := filepath.Join(s.Dir, "convert", app+"-"+s.now().UTC().Format("20060102150405"))
	cells := filepath.Join(dir, "cells")
	if err := os.MkdirAll(cells, 0o755); err != nil {
		return err
	}
	s.set(j, func(j *Job) { j.Export = dir })
	s.step(j, "Exporting its objects from "+bucket)
	out, err := s.celld(ctx, "cell", "list", "--all", "--bucket", bucket)
	if err != nil {
		return fmt.Errorf("list cells: %w", err)
	}
	n := 0
	for _, cell := range strings.Fields(out) {
		if _, err := s.celld(ctx, "cell", "export", cell, "--out", filepath.Join(cells, cell+".sqlite"), "--bucket", bucket); err != nil {
			return fmt.Errorf("export %s: %w", cell, err)
		}
		n++
	}
	s.note(j, fmt.Sprintf("%d objects", n))
	// KV values too large for a namespace's cell are kept apart, under kv/.
	if c, err := s.copyKVBlobs(ctx, bucket, filepath.Join(dir, "kv")); err != nil {
		return fmt.Errorf("KV values: %w", err)
	} else if c > 0 {
		s.note(j, fmt.Sprintf("%d large KV values", c))
	}
	if err := os.WriteFile(filepath.Join(dir, "migrate-celld.mjs"), migrateJS, 0o644); err != nil {
		return err
	}

	s.step(j, "Deploying "+app+" into the workerd pool "+app)
	if err := s.Deploy.ConvertPoolRecord(app); err != nil {
		return err
	}
	s.set(j, func(j *Job) { j.Moved = true })
	if err := s.Deploy.SetRuntime(ctx, app, "pool:"+app); err != nil {
		return fmt.Errorf("deploy into the pool: %w", err)
	}
	s.step(j, "Starting the pool")
	if err := s.Deploy.Start(ctx, app); err != nil {
		return fmt.Errorf("start the pool: %w", err)
	}

	for _, b := range r2s {
		s.step(j, "Copying the R2 bucket "+b)
		c, err := s.copyR2(ctx, app, b, func(n int) { s.progress(j, fmt.Sprintf("Copying the R2 bucket %s: %d objects", b, n)) })
		if err != nil {
			return fmt.Errorf("R2 %s: %w", b, err)
		}
		s.note(j, fmt.Sprintf("%d objects", c))
	}
	s.step(j, "Importing D1 databases, KV namespaces and Durable Objects")
	return s.importCells(ctx, j, dir)
}

// celld runs celld's CLI, answering its standard output.
func (s *Service) celld(ctx context.Context, args ...string) (string, error) {
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(ctx, s.CelldBin, args...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// retry runs f until it succeeds, a few times while the pool starts.
func retry(ctx context.Context, f func() error) error {
	var err error
	for i := 0; i < 12; i++ {
		if err = f(); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return err
}

func (s *Service) copyR2(ctx context.Context, app, bucket string, done func(int)) (int, error) {
	n, after := 0, ""
	for {
		objs, cursor, err := s.CelldR2.R2List(ctx, app, bucket, "", after, 1000)
		if err != nil {
			return n, err
		}
		for _, o := range objs {
			head, err := s.CelldR2.R2Head(ctx, app, bucket, o.Key)
			if err != nil {
				return n, err
			}
			var body bytes.Buffer
			if err := s.CelldR2.R2Get(ctx, app, bucket, o.Key, &body); err != nil {
				return n, err
			}
			h := head.HTTPMetadata
			opts := runtime.R2Put{
				ContentType: h["contentType"], ContentLanguage: h["contentLanguage"], ContentDisposition: h["contentDisposition"],
				ContentEncoding: h["contentEncoding"], CacheControl: h["cacheControl"], Custom: head.Custom,
			}
			data := body.Bytes()
			if err := retry(ctx, func() error {
				return s.PoolR2.R2Put(ctx, app, bucket, o.Key, bytes.NewReader(data), opts)
			}); err != nil {
				return n, fmt.Errorf("%s: %w", o.Key, err)
			}
			n++
			if n%25 == 0 {
				done(n)
			}
		}
		if cursor == "" || len(objs) == 0 {
			return n, nil
		}
		after = cursor
	}
}

// copyKVBlobs downloads the fleet bucket's kv/ objects into dir, by key.
func (s *Service) copyKVBlobs(ctx context.Context, fleet, dir string) (int, error) {
	if s.S3 == nil {
		return 0, errors.New("no S3 client for the fleet bucket")
	}
	bucket, prefix, _ := strings.Cut(strings.TrimPrefix(fleet, "s3://"), "/")
	if prefix != "" {
		prefix = strings.TrimSuffix(prefix, "/") + "/"
	}
	n, token := 0, ""
	for {
		l, err := s.S3.List(ctx, bucket, prefix+"kv/", "", token, 1000)
		if err != nil {
			return n, err
		}
		for _, o := range l.Objects {
			rel := strings.TrimPrefix(o.Key, prefix)
			if strings.Contains(rel, "..") {
				continue
			}
			res, err := s.S3.Get(ctx, bucket, o.Key)
			if err != nil {
				return n, err
			}
			path := filepath.Join(dir, filepath.FromSlash(rel))
			err = os.MkdirAll(filepath.Dir(path), 0o755)
			var f *os.File
			if err == nil {
				f, err = os.Create(path)
			}
			if err == nil {
				_, err = io.Copy(f, res.Body)
				if cerr := f.Close(); err == nil {
					err = cerr
				}
			}
			res.Body.Close()
			if err != nil {
				return n, err
			}
			n++
		}
		if l.Next == "" {
			return n, nil
		}
		token = l.Next
	}
}

// importCells runs migrate-celld.mjs against the pool, with a token that
// lasts the import.
func (s *Service) importCells(ctx context.Context, j *Job, dir string) error {
	secret, id, err := s.token(j.App)
	if err != nil {
		return err
	}
	defer s.dropToken(id)
	log := filepath.Join(dir, "import.log")
	script := fmt.Sprintf("node %s %s %s --replace --by-id > %s 2>&1", shq(filepath.Join(dir, "migrate-celld.mjs")), shq(j.App), shq(dir), shq(log))
	// While it runs: its latest line as the step.
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if b, err := os.ReadFile(log); err == nil {
					lines := strings.Split(strings.TrimSpace(string(b)), "\n")
					if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
						s.progress(j, "Importing: "+strings.TrimPrefix(last, "… "))
					}
				}
			}
		}
	}()
	defer close(stop)
	var code int
	err = retry(ctx, func() error {
		code, err = s.Podman.RunOnce(ctx, podman.RunSpec{
			Name: "homeflare-convert-" + j.App, Image: s.Image,
			Entrypoint: []string{"sh", "-c"}, Command: []string{script},
			Env:     map[string]string{"HOMEFLARE_API": s.APIURL, "CLOUDFLARE_API_TOKEN": secret},
			Volumes: []podman.RunVolume{{Source: s.Volume, Dest: s.Dir, Options: []string{"z"}}},
			Network: s.Network, Label: "homeflare.convert",
		})
		if err == nil && code != 0 {
			return fmt.Errorf("the import exited with %d", code)
		}
		return err
	})
	if f, ferr := os.Open(log); ferr == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if line := strings.TrimSpace(sc.Text()); line != "" && !strings.HasPrefix(line, "at ") && !strings.HasPrefix(line, "… ") {
				s.note(j, line)
			}
		}
		f.Close()
	}
	return err
}

func (s *Service) token(app string) (secret, id string, err error) {
	secret, id = auth.NewSecret(), auth.NewID()
	now := s.now()
	exp := now.Add(2 * time.Hour)
	err = s.Store.Update(func(st *store.State) error {
		if len(st.Users) == 0 {
			return errors.New("no users")
		}
		user := st.Users[0].ID
		var groups []store.PermissionRef
		for _, g := range builds.DeployGroups {
			groups = append(groups, store.PermissionRef{ID: g})
		}
		st.Tokens = append(st.Tokens, store.Token{
			ID: id, UserID: user, Name: "Convert " + app, Hash: auth.Hash(secret), Status: "active",
			IssuedOn: now, ModifiedOn: now, ExpiresOn: &exp,
			Policies: []store.Policy{{
				ID: auth.NewID(), Effect: "allow", PermissionGroups: groups,
				Resources: map[string]string{"com.cloudflare.api.account." + st.Account.ID: "*", "com.cloudflare.api.user." + user: "*"},
			}},
		})
		return nil
	})
	return secret, id, err
}

func (s *Service) dropToken(id string) {
	_ = s.Store.Update(func(st *store.State) error {
		for i, t := range st.Tokens {
			if t.ID == id {
				st.Tokens = append(st.Tokens[:i], st.Tokens[i+1:]...)
				break
			}
		}
		return nil
	})
}

// shq quotes s for sh.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
