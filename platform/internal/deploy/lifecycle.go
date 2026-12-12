package deploy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// ErrNoLifecycle means the runtime can't be stopped or removed.
var ErrNoLifecycle = errors.New("this runtime can't be stopped or removed")

func (s *Service) lifecycle() (runtime.Lifecycle, error) {
	l, ok := s.Runtime.(runtime.Lifecycle)
	if !ok {
		return nil, ErrNoLifecycle
	}
	return l, nil
}

func (s *Service) setStopped(app string, stopped bool) error {
	return s.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil {
			return fmt.Errorf("app %w", ErrNotFound)
		}
		a.Stopped = stopped
		return nil
	})
}

// Stop stops the Worker's runtime; it stays stopped across restarts and
// deploys until Start.
func (s *Service) Stop(ctx context.Context, app string) error {
	l, err := s.lifecycle()
	if err != nil {
		return err
	}
	unlock := s.lock(app)
	defer unlock()
	if err := s.setStopped(app, true); err != nil {
		return err
	}
	return l.Stop(ctx, app)
}

// Start starts a stopped Worker, or unarchives an archived one: its
// runtime unit is set up again and its domains come back online.
func (s *Service) Start(ctx context.Context, app string) error {
	unlock := s.lock(app)
	defer unlock()
	wasArchived := false
	err := s.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil {
			return fmt.Errorf("app %w", ErrNotFound)
		}
		wasArchived = a.Archived
		a.Stopped, a.Archived = false, false
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.Runtime.Ensure(ctx, app); err != nil {
		return err
	}
	if wasArchived && s.Edge != nil {
		s.Edge.Apply(ctx)
	}
	return nil
}

// Archive removes the Worker's runtime unit and takes its domains offline,
// keeping its fleet data, deployments, settings and domain entries.
// Deploys are refused until Start (unarchive).
func (s *Service) Archive(ctx context.Context, app string) error {
	l, err := s.lifecycle()
	if err != nil {
		return err
	}
	unlock := s.lock(app)
	defer unlock()
	err = s.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil {
			return fmt.Errorf("app %w", ErrNotFound)
		}
		a.Stopped, a.Archived = true, true
		return nil
	})
	if err != nil {
		return err
	}
	if err := l.Remove(ctx, app); err != nil {
		return fmt.Errorf("remove the runtime: %w", err)
	}
	if s.Edge != nil {
		s.Edge.Apply(ctx)
	}
	return nil
}

// Restart gives a running Worker a fresh runtime process.
func (s *Service) Restart(ctx context.Context, app string) error {
	l, err := s.lifecycle()
	if err != nil {
		return err
	}
	var stopped, found bool
	s.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			found, stopped = true, a.Stopped
		}
	})
	if !found {
		return fmt.Errorf("app %w", ErrNotFound)
	}
	if stopped {
		return UserError{errors.New("the Worker is stopped: start it instead")}
	}
	unlock := s.lock(app)
	defer unlock()
	return l.Restart(ctx, app)
}

// DeleteResult says what Delete removed.
type DeleteResult struct {
	Objects  int      `json:"objects"`  // fleet objects deleted
	Warnings []string `json:"warnings"` // parts that couldn't be removed
}

// Delete removes a Worker: its runtime, custom domains, deployments and
// builds, and with withData its fleet (deployments, Durable Objects, D1, KV
// and R2 data) and the D1/R2/KV entries it owns. Without withData those
// stay in the bucket and in the D1/R2/KV lists, and a new Worker with the
// same name picks them up again.
func (s *Service) Delete(ctx context.Context, app string, withData bool) (DeleteResult, error) {
	res := DeleteResult{Warnings: []string{}}
	var found bool
	var hostnames []string
	s.Store.View(func(st store.State) {
		found = st.FindApp(app) != nil
		for _, h := range st.Hostnames {
			if h.App == app {
				hostnames = append(hostnames, h.Name)
			}
		}
	})
	if !found {
		return res, fmt.Errorf("app %w", ErrNotFound)
	}
	unlock := s.lock(app)
	defer unlock()

	if l, err := s.lifecycle(); err == nil {
		if err := l.Remove(ctx, app); err != nil {
			return res, fmt.Errorf("remove the runtime: %w", err)
		}
		if withData {
			n, err := l.DeleteData(ctx, app)
			res.Objects = n
			if err != nil {
				return res, fmt.Errorf("delete the fleet data (%d objects removed so far; the Worker is stopped, try again): %w", n, err)
			}
		}
	} else if withData {
		res.Warnings = append(res.Warnings, "The runtime can't delete fleet data; remove it from the bucket yourself.")
	}
	if s.Edge != nil {
		for _, h := range hostnames {
			if err := s.Edge.Delete(ctx, h); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("custom domain %s: %v", h, err))
			}
		}
	}
	err := s.Store.Update(func(st *store.State) error {
		st.Apps = slices.DeleteFunc(st.Apps, func(a store.App) bool { return a.Name == app })
		st.Hostnames = slices.DeleteFunc(st.Hostnames, func(h store.Hostname) bool { return h.App == app })
		st.Builds = slices.DeleteFunc(st.Builds, func(b store.Build) bool { return b.App == app })
		if withData {
			st.D1 = slices.DeleteFunc(st.D1, func(d store.D1Database) bool { return d.App == app })
			st.R2 = slices.DeleteFunc(st.R2, func(b store.R2Bucket) bool { return b.App == app })
			st.KV = slices.DeleteFunc(st.KV, func(k store.KVNamespace) bool { return k.App == app })
			st.Queues = slices.DeleteFunc(st.Queues, func(q store.Queue) bool { return q.App == app })
		}
		// A Workflow is its Worker's class: without the Worker it can't run.
		// Its instances stay in the fleet unless the data goes too.
		st.Workflows = slices.DeleteFunc(st.Workflows, func(w store.Workflow) bool { return w.App == app })
		st.ContainerApps = slices.DeleteFunc(st.ContainerApps, func(c store.ContainerApp) bool { return c.App == app })
		// The Worker's no longer there to consume its queues.
		for i := range st.Queues {
			if c := st.Queues[i].Consumer; c != nil && c.Script == app {
				st.Queues[i].Consumer = nil
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	if err := os.RemoveAll(filepath.Join(s.BuildDir, app)); err != nil {
		res.Warnings = append(res.Warnings, "stored builds: "+err.Error())
	}
	// A pool Worker's default domain is an edge rule: drop it, or a Worker
	// made again under this name on celld is sent to the pool.
	if s.Edge != nil {
		s.Edge.Apply(ctx)
	}
	s.Log.Info("deleted worker", "app", app, "with_data", withData, "objects", res.Objects)
	return res, nil
}

// Runtimes are the runtimes an app can run on. "pool" runs it in a workerd
// pool: "pool" alone is the pool "default", "pool:<name>" another.
var Runtimes = []string{"celld", store.PoolRuntime}

// DefaultPool is the pool "pool" names, made on first use.
const DefaultPool = "default"

// parseRuntime splits "pool:<name>" into the runtime and the pool.
func parseRuntime(name string) (rt, pool string) {
	if rest, ok := strings.CutPrefix(name, store.PoolRuntime+":"); ok {
		return store.PoolRuntime, rest
	}
	if name == store.PoolRuntime {
		return name, DefaultPool
	}
	return name, ""
}

// Place gives a Worker that doesn't exist yet its runtime ("celld",
// "pool" or "pool:<name>", creating the pool if it's new; ""
// for NewAppRuntime), so its first deploy runs there. An existing Worker
// stays where it is: move it with SetRuntime.
func (s *Service) Place(app, runtime string) error {
	if err := ValidApp(app); err != nil {
		return UserError{err}
	}
	if runtime == "" {
		runtime = s.NewAppRuntime
	}
	name, pool := parseRuntime(runtime)
	if name == "" {
		name = "celld"
	}
	if !slices.Contains(Runtimes, name) {
		return UserError{fmt.Errorf("unknown runtime %q: use celld, pool or pool:<name>", runtime)}
	}
	if pool != "" {
		if err := s.EnsurePoolRecord(pool); err != nil {
			return err
		}
	}
	if name == "celld" {
		name = ""
	}
	return s.Store.Update(func(st *store.State) error {
		if st.FindApp(app) == nil {
			if name != store.PoolRuntime && st.FindPool(app) != nil {
				return UserError{fmt.Errorf("a Worker outside a workerd pool is a pool of its own, named after it, and the pool %s exists: pick another name, or run it in a pool", app)}
			}
			t := now(s.Now)
			st.Apps = append(st.Apps, store.App{Name: app, Runtime: name, Pool: pool, CreatedOn: t, ModifiedOn: t})
		}
		return nil
	})
}

// DeletePool deletes an empty pool: one with no Workers, D1, KV or R2.
func (s *Service) DeletePool(ctx context.Context, name string) error {
	var why []string
	found := false
	s.Store.View(func(st store.State) {
		p := st.FindPool(name)
		if p == nil {
			return
		}
		found, name = true, p.Name
		for _, a := range st.Apps {
			if a.Runtime == store.PoolRuntime && a.Pool == name {
				why = append(why, "the Worker "+a.Name)
			}
		}
		for _, d := range st.D1 {
			if d.Pool == name {
				why = append(why, "the D1 database "+d.Name)
			}
		}
		for _, n := range st.KV {
			if n.Pool == name {
				why = append(why, "the KV namespace "+n.Title)
			}
		}
		for _, b := range st.R2 {
			if b.Pool == name {
				why = append(why, "the R2 bucket "+b.Name)
			}
		}
	})
	if !found {
		return fmt.Errorf("pool %w", ErrNotFound)
	}
	if len(why) > 0 {
		return UserError{fmt.Errorf("the pool %s still holds %s: delete or move them first", name, strings.Join(why, ", "))}
	}
	if d, ok := s.Pools.(interface {
		DeletePool(ctx context.Context, pool string) error
	}); ok {
		if err := d.DeletePool(ctx, name); err != nil {
			return err
		}
	}
	return s.Store.Update(func(st *store.State) error {
		st.Pools = slices.DeleteFunc(st.Pools, func(p store.Pool) bool { return p.Name == name })
		return nil
	})
}

// PoolReconciler brings a pool up to date (its router, its instances), as
// after an app leaves it.
type PoolReconciler interface {
	EnsurePool(ctx context.Context, pool string) error
}

func (s *Service) SetRuntime(ctx context.Context, app, name string) error {
	name, poolName := parseRuntime(name)
	if !slices.Contains(Runtimes, name) {
		return UserError{fmt.Errorf("unknown runtime %q: use celld, pool or pool:<name>", name)}
	}
	var old, oldPool string
	var deployed, stopped bool
	found := false
	s.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			found, old, oldPool = true, a.RuntimeName(), a.Pool
			deployed = len(a.Deployments) > 0
			stopped = a.Stopped || a.Archived
		}
	})
	if !found {
		return fmt.Errorf("app %w", ErrNotFound)
	}
	if old == name && (name != store.PoolRuntime || oldPool == poolName) {
		return nil
	}
	if poolName != "" {
		if err := s.EnsurePoolRecord(poolName); err != nil {
			return err
		}
	} else {
		clash := false
		s.Store.View(func(st store.State) { clash = st.FindPool(app) != nil })
		if clash {
			return UserError{fmt.Errorf("outside a workerd pool %s is a pool of its own, named after it, but the pool %s exists", app, app)}
		}
	}
	// moved are the app's own D1 databases, R2 buckets and KV namespaces,
	// which become the pool's when it moves into one (as a deploy into the
	// pool would make them), and the app's again if the move is undone.
	var moved []store.ResourceRef
	set := func(name, pool string) error {
		return s.Store.Update(func(st *store.State) error {
			a := st.FindApp(app)
			if a == nil {
				return fmt.Errorf("app %w", ErrNotFound)
			}
			a.Runtime, a.Pool = name, pool
			if name == "celld" {
				a.Runtime = ""
			}
			if name == store.PoolRuntime {
				moved = append(moved, st.MoveIntoPool(app, pool)...)
			} else {
				st.ReturnToApp(app, moved)
				moved = nil
			}
			return nil
		})
	}
	// Remove the old runtime (its unit and network, or its place in a
	// pool); its data stays. A stopped unit would come back at the next
	// boot, still holding the app's name.
	if l, ok := s.Runtime.(runtime.Lifecycle); ok {
		unlock := s.lock(app)
		err := l.Remove(ctx, app)
		unlock()
		if err != nil {
			return fmt.Errorf("stop the %s runtime: %w", old, err)
		}
	}
	if err := set(name, poolName); err != nil {
		return err
	}
	// The pool it left serves it no more.
	if old == store.PoolRuntime && s.Pools != nil {
		if err := s.Pools.EnsurePool(ctx, oldPool); err != nil {
			s.Log.Warn("update the pool an app left", "pool", oldPool, "err", err)
		}
	}
	if !deployed {
		return nil
	}
	if _, err := s.Redeploy(ctx, app, "", "runtime"); err != nil {
		if rerr := set(old, oldPool); rerr != nil {
			return errors.Join(err, rerr)
		}
		// The old runtime was removed: deploy the app to it again.
		if !stopped {
			if _, eerr := s.Redeploy(ctx, app, "", "runtime"); eerr != nil {
				return errors.Join(err, fmt.Errorf("deploy to the %s runtime again: %w", old, eerr))
			}
		}
		return UserError{fmt.Errorf("deploy on %s: %w (the app stays on %s)", name, err, old)}
	}
	if s.Edge != nil {
		s.Edge.Apply(ctx)
	}
	return nil
}

// UndoConvert puts a Worker that was converting into its own workerd pool
// back on celld: its D1, KV and R2 records are its own again, the pool
// (holding only the copy) is deleted, and the current deployment deployed
// on celld unless the Worker is stopped.
func (s *Service) UndoConvert(ctx context.Context, app string) error {
	if l, ok := s.Runtime.(runtime.Lifecycle); ok {
		unlock := s.lock(app)
		err := l.Remove(ctx, app)
		unlock()
		if err != nil {
			return fmt.Errorf("leave the pool: %w", err)
		}
	}
	var deployed, stopped bool
	err := s.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil {
			return fmt.Errorf("app %w", ErrNotFound)
		}
		if a.Runtime == store.PoolRuntime && a.Pool != app {
			return UserError{fmt.Errorf("%s is in the pool %s, not its own", app, a.Pool)}
		}
		a.Runtime, a.Pool, a.CelldIDs = "", "", false
		deployed, stopped = len(a.Deployments) > 0, a.Stopped || a.Archived
		var refs []store.ResourceRef
		for _, d := range st.D1 {
			if d.Pool == app {
				refs = append(refs, store.ResourceRef{Kind: "d1", ID: d.UUID})
			}
		}
		for _, b := range st.R2 {
			if b.Pool == app {
				refs = append(refs, store.ResourceRef{Kind: "r2", ID: b.Name})
			}
		}
		for _, n := range st.KV {
			if n.Pool == app {
				refs = append(refs, store.ResourceRef{Kind: "kv", ID: n.ID})
			}
		}
		st.ReturnToApp(app, refs)
		return nil
	})
	if err != nil {
		return err
	}
	if s.Pools != nil {
		if err := s.DeletePool(ctx, app); err != nil && !errors.Is(err, ErrNotFound) {
			s.Log.Warn("delete a converting Worker's pool", "pool", app, "err", err)
		}
	}
	if deployed && !stopped {
		if _, err := s.Redeploy(ctx, app, "", "runtime"); err != nil {
			return fmt.Errorf("deploy on celld again: %w", err)
		}
	}
	if s.Edge != nil {
		s.Edge.Apply(ctx)
	}
	return nil
}

// EnsurePoolRecord makes the pool if it doesn't exist (a workerd pool with
// one instance, named after its use).
// ConvertPoolRecord makes the workerd pool a celld Worker converts into: its
// own name, and the account ID it already has as a pool of one, so deploys
// under that ID go on working.
func (s *Service) ConvertPoolRecord(app string) error {
	return s.Store.Update(func(st *store.State) error {
		// Its classes keep celld's namespace keys, so its objects keep
		// their IDs (an app may have stored them).
		if a := st.FindApp(app); a != nil {
			a.CelldIDs = true
		}
		// Its queues go with it by owner. A dead-letter queue nobody owns
		// that its consumers send to goes too, or the pool wouldn't list it.
		for _, q := range st.Queues {
			if q.Consumer == nil || q.Consumer.Script != app || q.Consumer.DeadLetterQueue == "" {
				continue
			}
			if d := st.FindQueue(q.Consumer.DeadLetterQueue); d != nil && d.App == "" && d.Pool == "" {
				d.App = app
			}
		}
		if p := st.FindPool(app); p != nil {
			if p.ID != store.FleetAccountID(app) {
				return UserError{fmt.Errorf("a workerd pool %s exists already: move %s into it instead", app, app)}
			}
			return nil
		}
		st.Pools = append(st.Pools, store.Pool{
			ID: store.FleetAccountID(app), Name: app, Runtime: "workerd",
			Instances: 1, CreatedOn: now(s.Now),
		})
		return nil
	})
}

func (s *Service) EnsurePoolRecord(name string) error {
	if !poolName.MatchString(name) {
		return UserError{fmt.Errorf("pool names are 1-40 lowercase letters, digits and hyphens, starting with a letter: %q", name)}
	}
	// "homeflare" is Homeflare's own account: the usage report's group for
	// the Workers outside any pool.
	if name == "homeflare" {
		return UserError{errors.New(`"homeflare" is Homeflare's own account, not a pool name`)}
	}
	return s.Store.Update(func(st *store.State) error {
		if st.FindPool(name) != nil {
			return nil
		}
		// A Worker outside a pool is a pool of one by its name.
		if a := st.FindApp(name); a != nil && a.Runtime != store.PoolRuntime {
			return UserError{fmt.Errorf("%q is the Worker %s's own pool (it runs on %s): pick another name", name, name, a.RuntimeName())}
		}
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return err
		}
		st.Pools = append(st.Pools, store.Pool{
			ID: hex.EncodeToString(id), Name: name, Runtime: "workerd",
			Instances: 1, CreatedOn: now(s.Now),
		})
		return nil
	})
}

var poolName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// ValidPoolName reports whether name can name a pool.
func ValidPoolName(name string) bool { return poolName.MatchString(name) && name != "homeflare" }

func now(f func() time.Time) time.Time {
	if f != nil {
		return f()
	}
	return time.Now()
}
