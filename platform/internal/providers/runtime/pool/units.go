package pool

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

// A pool's units: its network, and one Quadlet container per instance,
// homeflare-pool-<pool>-<n>.

// Network is the pool's own network: its instances, and the homeflare pod
// (Caddy, rustfs, the platform) joined to it. Pools can't reach each other.
func Network(pool string) string { return "homeflare-pool-" + pool }

// ContainersNetwork is the network a pool's Durable Objects' containers
// and their egress sidecars are on, with the pool's instances: nothing else
// joins it, and the pool engine fences its bridge. Its name is outside
// homeflare-pool-*, which the pod and the media worker join.
func ContainersNetwork(pool string) string { return "homeflare-poolctr-" + pool }

// The pool engine, inside an instance: the binary (copied into the pool's
// directory), the host Podman socket it's given, and the socket workerd
// uses.
const (
	engineBin      = "bin/homeflare-pool-engine"
	engineUpstream = "/run/homeflare-containers.sock"
	EngineSocket   = "/run/homeflare-engine.sock"
)

// EngineSession is the workerd sessionId of a pool's containers, which
// prefixes their names.
func EngineSession(pool string) string { return "hfpool-" + pool }

// Instance is the container (and host) name of the pool's nth instance.
func Instance(pool string, n int) string { return fmt.Sprintf("homeflare-pool-%s-%d", pool, n) }

func unitName(pool string, n int) string { return Instance(pool, n) + ".service" }

// InstanceSpec is what an instance's Quadlet file needs.
type InstanceSpec struct {
	Pool   string
	N      int
	Image  string // the runtime image (workerd)
	Volume string // the platform's data volume, holding <pools>/<pool>
	Subdir string // the pool's directory in it, e.g. pools/default
	Env    map[string]string
	// Caps on the instance's cgroup. Zero: none.
	MemoryMB  int
	CPUWeight int
	IOWeight  int
	Tasks     int
	// Engine, when the pool has containers: the host Podman socket (a path
	// or Quadlet specifier) and the pool engine's settings.
	EngineSocket string
	EngineEnv    map[string]string
}

// InstanceFile is the instance's Quadlet file. It holds the pool's bucket
// key and cluster key, so it's written 0600.
func InstanceFile(s InstanceSpec) string {
	name := Instance(s.Pool, s.N)
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }
	w("# Written by the Homeflare platform; changes are overwritten.\n")
	w("# Instance %d of the workerd pool %s: it serves every Worker of the pool,\n", s.N, s.Pool)
	w("# from base.capnp and the deployments in the pool's bucket.\n\n")
	w("[Unit]\nDescription=Homeflare pool %s, instance %d (workerd)\n", s.Pool, s.N)
	w("Wants=network-online.target\nAfter=network-online.target\nStartLimitIntervalSec=0\n\n")
	w("[Container]\nImage=%s\nContainerName=%s\nHostName=%s\n", s.Image, name, name)
	w("Network=%s.network\n", Network(s.Pool))
	engine := ""
	if s.EngineSocket != "" {
		// Containers: the pool engine relays workerd to the host's Podman
		// (SELinux would block the socket) and its containers sit on
		// their own network with this instance.
		w("Network=%s.network\n", ContainersNetwork(s.Pool))
		w("Volume=%s:%s\n", s.EngineSocket, engineUpstream)
		w("SecurityLabelDisable=true\n")
		engine = "/pool/" + engineBin + " & "
	}
	w("Mount=type=volume,source=%s,destination=/pool,subpath=%s,readonly=true\n", s.Volume, s.Subdir)
	w("Volume=%s:/data\n", name)
	env := map[string]string{}
	for k, v := range s.Env {
		env[k] = v
	}
	for k, v := range s.EngineEnv {
		env[k] = v
	}
	for _, k := range sortedKeys(env) {
		w("Environment=%s=%s\n", k, env[k])
	}
	w("Entrypoint=/bin/sh\n")
	w("Exec=-c \"mkdir -p /data/do /data/kv-cache /data/cache && %sexec /usr/local/bin/workerd serve --experimental /pool/base.capnp --cluster-advertise %s:%d\"\n", engine, name, ClusterPort)
	// SIGTERM: keep serving through the shutdown delay while /ready says
	// 503, then hand the Durable Objects to the other instances.
	w("StopTimeout=40\n\n")
	w("[Service]\nRestart=always\nRestartSec=5\nTimeoutStopSec=60\n")
	// A runaway guard, not a size: by default most of the machine's
	// memory, so a pool can grow as its Workers need.
	if s.MemoryMB > 0 {
		w("MemoryMax=%dM\n", s.MemoryMB)
	} else {
		w("MemoryMax=90%%\n")
	}
	if s.CPUWeight > 0 {
		w("CPUWeight=%d\n", s.CPUWeight)
	}
	if s.IOWeight > 0 {
		w("IOWeight=%d\n", s.IOWeight)
	}
	if s.Tasks > 0 {
		w("TasksMax=%d\n", s.Tasks)
	}
	w("\n[Install]\nWantedBy=default.target\n")
	return b.String()
}

// NetworkFile is the pool network's Quadlet file.
func NetworkFile(pool string) string {
	return "# Written by the Homeflare platform; changes are overwritten.\n" +
		"# The workerd pool " + pool + "'s own network; the homeflare pod joins it.\n" +
		"[Network]\nNetworkName=" + Network(pool) + "\n"
}

// ContainersNetworkFile is the containers network's Quadlet file. It isn't
// internal: a sidecar captures its container's traffic only with a route
// out, and the pool engine's fence keeps that route off the LAN.
func ContainersNetworkFile(pool string) string {
	return "# Written by the Homeflare platform; changes are overwritten.\n" +
		"# The workerd pool " + pool + "'s containers and their egress sidecars, with its instances.\n" +
		"[Network]\nNetworkName=" + ContainersNetwork(pool) + "\n"
}

// Units runs a pool's units through the user's systemd.
type Units interface {
	// Apply writes the pool's files (name -> content), removes its
	// instances' files not among them, and reloads systemd if any changed.
	Apply(ctx context.Context, pool string, files map[string]string) (changed bool, err error)
	State(ctx context.Context, unit string) (string, error)
	Start(ctx context.Context, unit string) error
	Restart(ctx context.Context, unit string) error
	Stop(ctx context.Context, unit string) error
	// Join joins the homeflare pod to the network.
	Join(ctx context.Context, network string) error
	// RemovePool stops the pool's instances and removes all its files
	// (instances and networks).
	RemovePool(ctx context.Context, pool string) error
}

// SystemdUnits writes Quadlet files into QuadletDir.
type SystemdUnits struct {
	QuadletDir  string
	JoinNetwork func(ctx context.Context, network string) error
	// LeaveNetwork takes the homeflare pod off a network and removes it.
	LeaveNetwork func(ctx context.Context, network string) error
	// RemoveVolume removes a volume; an instance's volume (its cache and
	// state) goes with the instance.
	RemoveVolume func(ctx context.Context, name string) error
}

func (u SystemdUnits) Apply(ctx context.Context, pool string, files map[string]string) (bool, error) {
	changed := false
	prefix := Instance(pool, 0)
	prefix = prefix[:len(prefix)-1] // homeflare-pool-<pool>-
	old, _ := filepath.Glob(filepath.Join(u.QuadletDir, prefix+"*.container"))
	for _, p := range old {
		rest := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), prefix), ".container")
		if strings.Trim(rest, "0123456789") != "" { // another pool, named <pool>-<x>
			continue
		}
		if _, keep := files[filepath.Base(p)]; !keep {
			instance := strings.TrimSuffix(filepath.Base(p), ".container")
			_ = u.Stop(ctx, instance+".service")
			if err := os.Remove(p); err != nil {
				return false, err
			}
			if u.RemoveVolume != nil {
				_ = u.RemoveVolume(ctx, instance)
			}
			changed = true
		}
	}
	for name, body := range files {
		p := filepath.Join(u.QuadletDir, name)
		if cur, err := os.ReadFile(p); err == nil && string(cur) == body {
			continue
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			return false, err
		}
		changed = true
	}
	if changed {
		conn, err := systemdbus.Connect(ctx)
		if err != nil {
			return false, fmt.Errorf("connect to user systemd: %w", err)
		}
		defer conn.Close()
		if err := conn.ReloadContext(ctx); err != nil {
			return false, fmt.Errorf("systemd reload: %w", err)
		}
	}
	return changed, nil
}

func (u SystemdUnits) RemovePool(ctx context.Context, pool string) error {
	if _, err := u.Apply(ctx, pool, map[string]string{}); err != nil {
		return err
	}
	for _, n := range []string{Network(pool), ContainersNetwork(pool)} {
		_ = u.Stop(ctx, n+"-network.service")
		if err := os.Remove(filepath.Join(u.QuadletDir, n+".network")); err != nil && !os.IsNotExist(err) {
			return err
		}
		if u.LeaveNetwork != nil {
			if err := u.LeaveNetwork(ctx, n); err != nil {
				return fmt.Errorf("remove network %s: %w", n, err)
			}
		}
	}
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	return conn.ReloadContext(ctx)
}

func (u SystemdUnits) State(ctx context.Context, unit string) (string, error) {
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return "", fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	p, err := conn.GetUnitPropertyContext(ctx, unit, "ActiveState")
	if err != nil {
		return "", fmt.Errorf("query %s: %w", unit, err)
	}
	return strings.Trim(p.Value.String(), `"`), nil
}

func (u SystemdUnits) job(ctx context.Context, what, unit string, start func(*dbus.Conn) func(context.Context, string, string, chan<- string) (int, error)) error {
	conn, err := systemdbus.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect to user systemd: %w", err)
	}
	defer conn.Close()
	done := make(chan string, 1)
	if _, err := start(conn)(ctx, unit, "replace", done); err != nil {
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

func (u SystemdUnits) Start(ctx context.Context, unit string) error {
	return u.job(ctx, "start", unit, func(c *dbus.Conn) func(context.Context, string, string, chan<- string) (int, error) {
		return c.StartUnitContext
	})
}

func (u SystemdUnits) Restart(ctx context.Context, unit string) error {
	return u.job(ctx, "restart", unit, func(c *dbus.Conn) func(context.Context, string, string, chan<- string) (int, error) {
		return c.RestartUnitContext
	})
}

func (u SystemdUnits) Stop(ctx context.Context, unit string) error {
	err := u.job(ctx, "stop", unit, func(c *dbus.Conn) func(context.Context, string, string, chan<- string) (int, error) {
		return c.StopUnitContext
	})
	if err != nil && strings.Contains(err.Error(), "not loaded") {
		return nil
	}
	return err
}

func (u SystemdUnits) Join(ctx context.Context, network string) error {
	if u.JoinNetwork == nil {
		return nil
	}
	return u.JoinNetwork(ctx, network)
}

var errNoUnits = errors.New("HOMEFLARE_QUADLET_DIR not set: the platform can't run pools")
