package builds

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	godbus "github.com/godbus/dbus/v5"

	"github.com/coreos/go-systemd/v22/dbus"

	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
)

// Runner runs build.sh for one build directory and returns when it's done.
// The script reports through files in the directory; an error here means it
// couldn't be run (or was stopped).
type Runner interface {
	Run(ctx context.Context, id, dir string) error
}

// LocalRunner runs the build script directly, as the platform's user. For
// development, or hosts where the platform runs outside a container.
type LocalRunner struct {
	Script string // path to deploy/builder/build.sh
}

func (l LocalRunner) Run(ctx context.Context, id, dir string) error {
	cmd := exec.CommandContext(ctx, "bash", l.Script, dir)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil && ctx.Err() == nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil // the script's own failure; status and log say why
		}
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return ctx.Err()
}

// SystemdRunner starts each build as a transient unit in the user's systemd
// (the same bus the runtimes use), running the builder image with Podman:
// homeflare-build-<id>.service. The build directory is on a volume the
// platform shares, mounted at the same path in both containers.
type SystemdRunner struct {
	Podman  string // podman on the host, e.g. /usr/bin/podman
	Image   string // localhost/homeflare-builder:latest
	Volume  string // homeflare-builds, mounted at MountAt
	MountAt string // /builds
	Cache   string // optional volume for package manager caches, at /cache
	Network string // homeflare, so builds reach the platform as http://homeflare:8787
	Memory  string // optional podman --memory limit, e.g. 4g
}

func (s SystemdRunner) unit(id string) string { return "homeflare-build-" + id + ".service" }

func (s SystemdRunner) command(id, dir string) []string {
	args := []string{s.Podman, "run", "--rm", "--name", "homeflare-build-" + id,
		"--network", s.Network, "--pull", "never",
		"-v", s.Volume + ":" + s.MountAt + ":z", "-e", "HF_BUILD_DIR=" + dir}
	if s.Cache != "" {
		args = append(args, "-v", s.Cache+":/cache")
	}
	if s.Memory != "" {
		args = append(args, "--memory", s.Memory)
	}
	return append(args, s.Image, dir)
}

func (s SystemdRunner) Run(ctx context.Context, id, dir string) error {
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	unit := s.unit(id)
	props := []dbus.Property{
		dbus.PropDescription("Homeflare build " + id),
		dbus.PropExecStart(s.command(id, dir), false),
		{Name: "CollectMode", Value: godbus.MakeVariant("inactive-or-failed")},
		{Name: "KillMode", Value: godbus.MakeVariant("mixed")},
	}
	done := make(chan string, 1)
	if _, err := conn.StartTransientUnitContext(ctx, unit, "fail", props, done); err != nil {
		return fmt.Errorf("start %s: %w", unit, err)
	}
	select {
	case res := <-done:
		if res != "done" {
			return fmt.Errorf("start %s: %s", unit, res)
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, _ = conn.StopUnitContext(stop, unit, "replace", nil)
			cancel()
			return ctx.Err()
		case <-tick.C:
		}
		p, err := conn.GetUnitPropertyContext(ctx, unit, "ActiveState")
		if err != nil {
			return nil // collected: it finished
		}
		switch strings.Trim(p.Value.String(), `"`) {
		case "inactive", "failed":
			return nil
		}
	}
}
