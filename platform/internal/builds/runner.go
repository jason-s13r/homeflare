package builds

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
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

// PodmanRunner runs each build as a one-off container of the builder image
// (homeflare-build-<id>), through the Podman socket the platform has: a plain
// container, never a systemd unit, removed once it's done. The build
// directory is on a volume the platform shares, mounted at the same path in
// both containers.
type PodmanRunner struct {
	Podman  OneOff
	Image   string // localhost/homeflare-builder:latest
	Volume  string // homeflare-builds, mounted at MountAt
	MountAt string // /builds
	Cache   string // optional volume for package manager caches, at /cache
	Network string // homeflare, so builds reach the platform as http://homeflare:8787
	Memory  int64  // optional memory limit in bytes
}

// OneOff runs a container to its end (podman.Client).
type OneOff interface {
	RunOnce(ctx context.Context, s podman.RunSpec) (int, error)
}

func (p PodmanRunner) spec(id, dir string) podman.RunSpec {
	vols := []podman.RunVolume{{Source: p.Volume, Dest: p.MountAt, Options: []string{"z"}}}
	if p.Cache != "" {
		vols = append(vols, podman.RunVolume{Source: p.Cache, Dest: "/cache"})
	}
	return podman.RunSpec{
		Name: "homeflare-build-" + id, Image: p.Image, Command: []string{dir},
		Env: map[string]string{"HF_BUILD_DIR": dir}, Volumes: vols,
		Network: p.Network, Memory: p.Memory, Label: "homeflare.build",
	}
}

func (p PodmanRunner) Run(ctx context.Context, id, dir string) error {
	// The script's own failure (a non-zero exit) is in the build's status and
	// log; only failing to run it is an error here.
	_, err := p.Podman.RunOnce(ctx, p.spec(id, dir))
	return err
}
