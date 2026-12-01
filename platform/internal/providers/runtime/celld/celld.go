// Package celld is the celld runtime provider. Everything that knows about
// celld (its CLI, config rules, fleet layout and unit naming) lives here.
//
// celld runs one application per fleet, so each app is its own fleet under
// <bucket>/apps/<app>, served by a homeflare-runtime@<app> unit on each node.
package celld

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// Units starts and inspects homeflare-runtime@<app> units (systemd in production).
type Units interface {
	Ensure(ctx context.Context, app string) error
	State(ctx context.Context, app string) (string, error)
}

type Runtime struct {
	Bin       string // celld executable
	BucketFor func(app string) string
	Units     Units
}

var _ runtime.Runtime = (*Runtime)(nil)

var versionLine = regexp.MustCompile(`Current Version ID:\s*([0-9a-f]+)`)

// Deploy converts the project's Wrangler config and runs `celld deploy` on a
// copy of the project with the converted wrangler.json.
func (r *Runtime) Deploy(ctx context.Context, req runtime.DeployRequest) (runtime.DeployResult, error) {
	cfg, err := wrangler.Load(req.ProjectDir)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	cfg, err = cfg.ForEnv(req.Env)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	conv, err := Convert(cfg, Options{Name: req.App, Secrets: req.Secrets, VersionID: req.VersionID})
	if err != nil {
		return runtime.DeployResult{}, err
	}

	work, err := os.MkdirTemp("", "homeflare-deploy-*")
	if err != nil {
		return runtime.DeployResult{}, err
	}
	defer os.RemoveAll(work)
	if err := copyProject(req.ProjectDir, work); err != nil {
		return runtime.DeployResult{}, fmt.Errorf("copy project: %w", err)
	}
	b, err := json.MarshalIndent(conv.Config, "", "  ")
	if err != nil {
		return runtime.DeployResult{}, err
	}
	if err := os.WriteFile(filepath.Join(work, "wrangler.json"), b, 0o600); err != nil {
		return runtime.DeployResult{}, err
	}

	cmd := exec.CommandContext(ctx, r.Bin, "deploy", work, "--bucket", r.BucketFor(req.App))
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return runtime.DeployResult{}, fmt.Errorf("celld deploy failed: %w\n%s", err, tail(out.String(), 40))
	}
	m := versionLine.FindStringSubmatch(out.String())
	if m == nil {
		return runtime.DeployResult{}, fmt.Errorf("celld deploy: no version ID in output\n%s", tail(out.String(), 20))
	}
	return runtime.DeployResult{RuntimeVersion: m[1], Routes: conv.Routes, Warnings: conv.Warnings}, nil
}

func (r *Runtime) Ensure(ctx context.Context, app string) error {
	if r.Units == nil {
		return nil
	}
	return r.Units.Ensure(ctx, app)
}

func (r *Runtime) Status(ctx context.Context, app string) (runtime.AppStatus, error) {
	st := runtime.AppStatus{App: app, State: "unknown"}
	if r.Units == nil {
		return st, nil
	}
	state, err := r.Units.State(ctx, app)
	if err != nil {
		return st, err
	}
	st.State = state
	st.Active = state == "active"
	return st, nil
}

// copyProject copies src to dst, skipping wrangler configs (replaced by the
// converted one) and local state/dependency directories that celld rebuilds.
func copyProject(src, dst string) error {
	skipDirs := map[string]bool{".celld": true, ".git": true, ".wrangler": true}
	skipFiles := map[string]bool{}
	for _, f := range wrangler.ConfigFiles {
		skipFiles[f] = true
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if filepath.Dir(rel) == "." && skipFiles[d.Name()] {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // don't follow links out of the project
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
}

func tail(s string, lines int) string {
	parts := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}
