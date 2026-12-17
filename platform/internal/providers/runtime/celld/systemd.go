package celld

import (
	"context"
	"errors"
	"fmt"
	"github.com/jason-s13r/homeflare/platform/internal/safepath"
	"os"
	"path/filepath"
	"strings"

	"github.com/coreos/go-systemd/v22/dbus"

	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
)

// SystemdUnits manages homeflare-runtime@<app> Quadlet instances through the user's
// systemd (the platform container mounts the user bus and Quadlet directory).
type SystemdUnits struct {
	// QuadletDir is the user's Quadlet directory holding homeflare-runtime@.container.
	QuadletDir string
	// DropIn returns per-app Quadlet settings (the [Container] section's
	// lines), written to homeflare-runtime@<app>.container.d/10-homeflare.conf.
	// Empty means no drop-in.
	DropIn func(app string) string
	// Join connects what each runtime must reach and be reached by (the
	// homeflare pod, the media worker) to the runtime's own network, after
	// it starts. Leave undoes it when the runtime is removed.
	Join  func(ctx context.Context, app string) error
	Leave func(ctx context.Context, app string) error
	// Template names the Quadlet template the app's unit links to
	// (for another runtime). Nil or "" means
	// homeflare-runtime@.container, celld's.
	Template func(app string) string
}

// DefaultTemplate is celld's Quadlet template.
const DefaultTemplate = "homeflare-runtime@.container"

func (u SystemdUnits) template(app string) string {
	if u.Template != nil {
		if t := u.Template(app); t != "" {
			return t
		}
	}
	return DefaultTemplate
}

// Network is the network an app's runtime runs on, its own: runtimes
// can't reach each other or the rest of Homeflare's network, only what's
// joined to it.
func Network(app string) string { return "homeflare-rt-" + app }

// writeNetwork writes the Quadlet file for the app's network and reports
// whether it changed.
func (u SystemdUnits) writeNetwork(app string) (bool, error) {
	if !safepath.Name(app) {
		return false, fmt.Errorf("%q can't name a unit file", app)
	}
	path := filepath.Join(u.QuadletDir, Network(app)+".network")
	body := "# Written by the Homeflare platform; changes are overwritten.\n" +
		"# homeflare-runtime-" + app + "'s own network. The homeflare pod (as\n" +
		"# \"homeflare\") and the media worker are joined to it after it starts.\n" +
		"[Network]\nNetworkName=" + Network(app) + "\n"
	if old, err := os.ReadFile(path); err == nil && string(old) == body {
		return false, nil
	}
	return true, os.WriteFile(path, []byte(body), 0o644)
}

// join runs Join, if set.
func (u SystemdUnits) join(ctx context.Context, app string) error {
	if u.Join == nil {
		return nil
	}
	if err := u.Join(ctx, app); err != nil {
		return fmt.Errorf("join %s: %w", Network(app), err)
	}
	return nil
}

// writeDropIn writes the app's drop-in and reports whether it changed.
func (u SystemdUnits) writeDropIn(app string) (bool, error) {
	if !safepath.Name(app) {
		return false, fmt.Errorf("%q can't name a unit file", app)
	}
	dir := filepath.Join(u.QuadletDir, "homeflare-runtime@"+app+".container.d")
	path := filepath.Join(dir, "10-homeflare.conf")
	var body string
	if u.DropIn != nil {
		body = u.DropIn(app)
	}
	// Its own network (the template names none).
	net := "Network=" + Network(app) + ".network\n"
	if i := strings.Index(body, "[Container]\n"); i >= 0 {
		i += len("[Container]\n")
		body = body[:i] + net + body[i:]
	} else {
		body += "\n[Container]\n" + net
	}
	body = "# Written by the Homeflare platform; changes are overwritten.\n" + body
	if old, err := os.ReadFile(path); err == nil && string(old) == body {
		return false, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	// It holds the app's telemetry token, so keep it private.
	return true, os.WriteFile(path, []byte(body), 0o600)
}

func unitName(app string) string { return "homeflare-runtime@" + app + ".service" }

// Ensure links homeflare-runtime@<app>.container to the template (so it starts at
// boot), reloads systemd if the link is new, and starts the unit if needed.
func (u SystemdUnits) Ensure(ctx context.Context, app string) error {
	if !safepath.Name(app) {
		return fmt.Errorf("%q can't name a unit file", app)
	}
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()

	reload, relinked := false, false
	link := filepath.Join(u.QuadletDir, "homeflare-runtime@"+app+".container")
	tmpl := u.template(app)
	if target, err := os.Readlink(link); errors.Is(err, os.ErrNotExist) {
		if err := os.Symlink(tmpl, link); err != nil {
			return fmt.Errorf("create %s: %w", link, err)
		}
		reload = true
	} else if err != nil {
		return err
	} else if target != tmpl {
		// The app moved to another runtime: same unit, another template.
		if err := os.Remove(link); err != nil {
			return err
		}
		if err := os.Symlink(tmpl, link); err != nil {
			return fmt.Errorf("create %s: %w", link, err)
		}
		reload, relinked = true, true
	}
	netChanged, err := u.writeNetwork(app)
	if err != nil {
		return fmt.Errorf("write %s: %w", Network(app), err)
	}
	reload = reload || netChanged
	changed, err := u.writeDropIn(app)
	if err != nil {
		return fmt.Errorf("write %s drop-in: %w", unitName(app), err)
	}
	changed = changed || relinked
	if reload || changed {
		if err := conn.ReloadContext(ctx); err != nil {
			return fmt.Errorf("systemd reload: %w", err)
		}
	}

	state, err := activeState(ctx, conn, unitName(app))
	if err != nil {
		return err
	}
	running := state == "active" || state == "activating"
	if running && !changed {
		return u.join(ctx, app) // running nodes pick up new deployments themselves
	}
	done := make(chan string, 1)
	start := conn.StartUnitContext
	if running {
		start = conn.RestartUnitContext // new settings need a new container
	}
	if _, err := start(ctx, unitName(app), "replace", done); err != nil {
		return fmt.Errorf("start %s: %w", unitName(app), err)
	}
	select {
	case res := <-done:
		if res != "done" {
			return fmt.Errorf("start %s: %s", unitName(app), res)
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	return u.join(ctx, app)
}

func (u SystemdUnits) State(ctx context.Context, app string) (string, error) {
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return "", fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	return activeState(ctx, conn, unitName(app))
}

func activeState(ctx context.Context, conn *dbus.Conn, unit string) (string, error) {
	p, err := conn.GetUnitPropertyContext(ctx, unit, "ActiveState")
	if err != nil {
		return "", fmt.Errorf("query %s: %w", unit, err)
	}
	return strings.Trim(p.Value.String(), `"`), nil
}

// run starts a job (stop, restart) on the unit and waits for it.
func (u SystemdUnits) run(ctx context.Context, conn *dbus.Conn, what string, start func(context.Context, string, string, chan<- string) (int, error), unit string) error {
	done := make(chan string, 1)
	if _, err := start(ctx, unit, "replace", done); err != nil {
		return fmt.Errorf("%s %s: %w", what, unit, err)
	}
	select {
	case res := <-done:
		if res != "done" {
			return fmt.Errorf("%s %s: %s", what, unit, res)
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// Stop stops the app's runtime and unlinks it, so it stays stopped after a
// reboot. Ensure links and starts it again.
func (u SystemdUnits) Stop(ctx context.Context, app string) error {
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	link := filepath.Join(u.QuadletDir, "homeflare-runtime@"+app+".container")
	if _, err := os.Lstat(link); err == nil {
		if err := u.run(ctx, conn, "stop", conn.StopUnitContext, unitName(app)); err != nil {
			return err
		}
		if err := os.Remove(link); err != nil {
			return err
		}
		return conn.ReloadContext(ctx)
	}
	return nil
}

// Restart restarts a running runtime (a fresh container).
func (u SystemdUnits) Restart(ctx context.Context, app string) error {
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	return u.run(ctx, conn, "restart", conn.RestartUnitContext, unitName(app))
}

// Remove stops the runtime and removes its unit link and drop-in.
func (u SystemdUnits) Remove(ctx context.Context, app string) error {
	if err := u.Stop(ctx, app); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(u.QuadletDir, "homeflare-runtime@"+app+".container.d")); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(u.QuadletDir, Network(app)+".network")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if u.Leave != nil {
		if err := u.Leave(ctx, app); err != nil {
			return fmt.Errorf("remove %s: %w", Network(app), err)
		}
	}
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	// The network's oneshot stays "active" after its network is gone: stop
	// it, or a Worker made again under this name never gets its network.
	_ = u.run(ctx, conn, "stop", conn.StopUnitContext, Network(app)+"-network.service")
	_ = conn.ResetFailedUnitContext(ctx, unitName(app))
	return conn.ReloadContext(ctx)
}
