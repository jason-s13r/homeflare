package pool

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// containersFile holds a deployment's (and, in the pool's directory, the
// whole pool's) container classes by class key, for the pool engine.
const containersFile = "containers.json"

// containerClasses fills app.Containers from Wrangler's `containers` entries
// (cfg, converted) and the Worker's container applications, which carry the
// images Wrangler pushed. A class whose image isn't pushed yet runs without a
// container until its application is made (Wrangler does that next).
func (r *Runtime) containerClasses(app *App, pool string, cfg any) error {
	entries := list(cfg)
	if len(entries) == 0 {
		return nil
	}
	if r.Containers == nil {
		return fmt.Errorf("%w: containers need HOMEFLARE_CONTAINERS=on", ErrUnsupported)
	}
	app.Containers = map[string]ContainerClass{}
	for _, e := range entries {
		m, _ := e.(map[string]any)
		class := str0(m["class_name"])
		if class == "" {
			continue
		}
		image := str0(m["image"])
		// A Dockerfile, not an image: Wrangler builds and pushes it, and
		// the application it makes then names the image.
		if r.Containers.Registry == "" || !strings.HasPrefix(image, r.Containers.Registry+"/") {
			image = ""
		}
		t := str0(m["instance_type"])
		if t == "" {
			t = "dev"
		}
		app.Containers[class] = ContainerClass{Image: image, InstanceType: t, Privileged: slices.Contains(r.Containers.Privileged, class)}
	}
	app.Engine = Engine{Socket: EngineSocket, Session: EngineSession(pool), Sidecar: r.Containers.Sidecar}
	return nil
}

// copyEngine puts the pool engine binary in the pool's directory, which
// instances mount at /pool.
func (r *Runtime) copyEngine(dir string) error {
	src, err := os.Open(r.Containers.EngineBin)
	if err != nil {
		return err
	}
	defer src.Close()
	dst := filepath.Join(dir, engineBin)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if a, err := os.Stat(r.Containers.EngineBin); err == nil {
		if b, err := os.Stat(dst); err == nil && a.Size() == b.Size() && !a.ModTime().After(b.ModTime()) {
			return nil
		}
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// engineEnv is the pool engine's settings for an instance.
func (r *Runtime) engineEnv(pool, instance string) map[string]string {
	c := r.Containers
	return map[string]string{
		"HF_ENGINE_UPSTREAM": engineUpstream, "HF_ENGINE_LISTEN": EngineSocket,
		"HF_ENGINE_SESSION": EngineSession(pool), "HF_POOL": pool, "HF_INSTANCE": instance,
		"HF_CONTAINERS_NETWORK": ContainersNetwork(pool), "HF_CLASSES": "/pool/" + containersFile,
		"HF_MEMORY_BUDGET_MB": strconv.Itoa(c.MemoryBudgetMB),
		"HF_REGISTRY":         c.Registry, "HF_REGISTRY_AUTH": c.RegistryAuth,
		"HF_FENCE_IMAGE": c.FenceImage, "HF_ROOTLESS_NETNS": c.RootlessNetns,
		"HF_EDGE_DNAT": c.EdgeDNAT, "HF_PRIVATE_PORTS": fmt.Sprintf("%d,%d,%d", ClusterPort, HTTPPort, AdminPort),
	}
}
