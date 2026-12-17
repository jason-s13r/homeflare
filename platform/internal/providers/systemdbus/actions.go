package systemdbus

import (
	"context"
	"fmt"
	"time"
)

// UnitAction starts, stops or restarts a user unit and waits for systemd's
// job to finish. A Quadlet container's unit runs `podman run --replace`, so
// restarting it makes a new container from the image its tag names now.
func UnitAction(ctx context.Context, unit, action string) error {
	conn, err := Connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	done := make(chan string, 1)
	switch action {
	case "start":
		_, err = conn.StartUnitContext(ctx, unit, "replace", done)
	case "stop":
		_, err = conn.StopUnitContext(ctx, unit, "replace", done)
	case "restart":
		_, err = conn.RestartUnitContext(ctx, unit, "replace", done)
	default:
		return fmt.Errorf("unknown action %q", action)
	}
	if err != nil {
		return fmt.Errorf("%s %s: %w", action, unit, err)
	}
	select {
	case res := <-done:
		if res != "done" {
			return fmt.Errorf("%s %s: systemd says %s; its Output tab has the details", action, unit, res)
		}
	case <-ctx.Done():
		return fmt.Errorf("%s %s: still running after 3 minutes", action, unit)
	}
	return nil
}
