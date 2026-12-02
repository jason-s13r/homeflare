package hostinfo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	godbus "github.com/godbus/dbus/v5"

	"github.com/coreos/go-systemd/v22/dbus"

	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
)

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Local runs Script directly: for development, or a platform running on
// the host itself.
type Local struct {
	Dir string // a scratch directory
}

func (l Local) Discover(ctx context.Context) (Result, error) {
	dir := filepath.Join(l.Dir, ".discover-"+newID())
	defer cleanup(dir)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "sh", "-c", Script, "sh", dir).CombinedOutput(); err != nil {
		return Result{}, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return Parse(dir), nil
}

// Systemd runs Script on the host as a transient --user unit. It writes
// into Volume (a Podman volume the platform has mounted at Dir), found on
// the host with podman volume inspect.
type Systemd struct {
	Podman string // /usr/bin/podman
	Volume string // homeflare-builds
	Dir    string // where the platform sees that volume
}

// hostScript finds the volume's directory on the host and runs Script there.
func (s Systemd) hostScript(id string) string {
	return fmt.Sprintf(`mp=$(%s volume inspect %s --format '{{.Mountpoint}}') || exit 1
set -- "$mp/.discover-%s"
PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
%s`, s.Podman, s.Volume, id, Script)
}

func (s Systemd) Discover(ctx context.Context) (Result, error) {
	id := newID()
	dir := filepath.Join(s.Dir, ".discover-"+id)
	defer cleanup(dir)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	unit := "homeflare-discover-" + id + ".service"
	props := []dbus.Property{
		dbus.PropDescription("Homeflare: list containers and listening services"),
		dbus.PropExecStart([]string{"/bin/sh", "-c", s.hostScript(id)}, true),
		dbus.PropType("oneshot"),
		{Name: "CollectMode", Value: godbus.MakeVariant("inactive-or-failed")},
	}
	done := make(chan string, 1)
	if _, err := conn.StartTransientUnitContext(ctx, unit, "fail", props, done); err != nil {
		return Result{}, fmt.Errorf("start %s: %w", unit, err)
	}
	// A oneshot unit's start job finishes when the script does.
	select {
	case res := <-done:
		if res != "done" {
			return Result{}, fmt.Errorf("%s: %s (journalctl --user -u %s)", unit, res, unit)
		}
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	if _, err := os.Stat(filepath.Join(dir, "status")); err != nil {
		return Result{}, errNoStatus
	}
	return Parse(dir), nil
}
