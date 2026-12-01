package celld

import (
	"context"
	"errors"
	"fmt"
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
}

func unitName(app string) string { return "homeflare-runtime@" + app + ".service" }

// Ensure links homeflare-runtime@<app>.container to the template (so it starts at
// boot), reloads systemd if the link is new, and starts the unit if needed.
func (u SystemdUnits) Ensure(ctx context.Context, app string) error {
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()

	link := filepath.Join(u.QuadletDir, "homeflare-runtime@"+app+".container")
	if _, err := os.Lstat(link); errors.Is(err, os.ErrNotExist) {
		if err := os.Symlink("homeflare-runtime@.container", link); err != nil {
			return fmt.Errorf("create %s: %w", link, err)
		}
		if err := conn.ReloadContext(ctx); err != nil {
			return fmt.Errorf("systemd reload: %w", err)
		}
	} else if err != nil {
		return err
	}

	state, err := activeState(ctx, conn, unitName(app))
	if err != nil {
		return err
	}
	if state == "active" || state == "activating" {
		return nil // running nodes pick up new deployments themselves
	}
	done := make(chan string, 1)
	if _, err := conn.StartUnitContext(ctx, unitName(app), "replace", done); err != nil {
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
	return nil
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
