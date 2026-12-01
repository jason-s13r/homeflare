package caddy

import (
	"context"
	"fmt"

	"github.com/coreos/go-systemd/v22/dbus"
)

// SystemdReloader reloads caddy.service (whose ExecReload runs `caddy reload`).
type SystemdReloader struct {
	Unit string // default caddy.service
}

func (s SystemdReloader) Reload(ctx context.Context) error {
	unit := s.Unit
	if unit == "" {
		unit = "caddy.service"
	}
	conn, err := dbus.NewUserConnectionContext(ctx)
	if err != nil {
		return fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	done := make(chan string, 1)
	if _, err := conn.ReloadUnitContext(ctx, unit, "replace", done); err != nil {
		return fmt.Errorf("reload %s: %w", unit, err)
	}
	select {
	case res := <-done:
		if res != "done" {
			return fmt.Errorf("reload %s: %s (check: journalctl --user -u %s)", unit, res, unit)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
