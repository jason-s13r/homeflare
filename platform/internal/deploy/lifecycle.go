package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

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
	s.Log.Info("deleted worker", "app", app, "with_data", withData, "objects", res.Objects)
	return res, nil
}

// Runtimes are the runtimes an app can run on.
var Runtimes = []string{"celld", "workerd"}

// SetRuntime moves the app to another runtime and deploys its current build
// there. Each runtime keeps its own data: the app starts with empty storage
// on the new one, and what it stored on the old one stays (moving back finds
// it again). If the deploy fails, the app goes back to the old runtime.
func (s *Service) SetRuntime(ctx context.Context, app, name string) error {
	if !slices.Contains(Runtimes, name) {
		return UserError{fmt.Errorf("unknown runtime %q: use celld or workerd", name)}
	}
	var old string
	var deployed, stopped bool
	found := false
	s.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			found, old = true, a.RuntimeName()
			deployed = len(a.Deployments) > 0
			stopped = a.Stopped || a.Archived
		}
	})
	if !found {
		return fmt.Errorf("app %w", ErrNotFound)
	}
	if old == name {
		return nil
	}
	set := func(name string) error {
		return s.Store.Update(func(st *store.State) error {
			a := st.FindApp(app)
			if a == nil {
				return fmt.Errorf("app %w", ErrNotFound)
			}
			a.Runtime = name
			if name == "celld" {
				a.Runtime = ""
			}
			return nil
		})
	}
	// Stop the old runtime: its unit link goes, so the new one's Ensure
	// links the unit to its own template.
	if l, ok := s.Runtime.(runtime.Lifecycle); ok {
		unlock := s.lock(app)
		err := l.Stop(ctx, app)
		unlock()
		if err != nil {
			return fmt.Errorf("stop the %s runtime: %w", old, err)
		}
	}
	if err := set(name); err != nil {
		return err
	}
	if !deployed {
		return nil
	}
	if _, err := s.Redeploy(ctx, app, "", "runtime"); err != nil {
		if rerr := set(old); rerr != nil {
			return errors.Join(err, rerr)
		}
		if !stopped {
			if eerr := s.Runtime.Ensure(ctx, app); eerr != nil {
				return errors.Join(err, fmt.Errorf("start the %s runtime again: %w", old, eerr))
			}
		}
		return UserError{fmt.Errorf("deploy on %s: %w (the app stays on %s)", name, err, old)}
	}
	return nil
}
