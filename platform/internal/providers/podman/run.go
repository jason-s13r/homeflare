package podman

// One-off containers: a job (a git build) that runs to its end, then goes.
// Plain Podman containers, never systemd units: removed once they exit, and
// any left by a platform that stopped mid-job are pruned by the next one.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// RunSpec is a one-off container.
type RunSpec struct {
	Name    string
	Image   string
	Command []string
	// Entrypoint replaces the image's (nil keeps it).
	Entrypoint []string
	Env        map[string]string
	Volumes    []RunVolume
	Network    string
	Memory     int64 // bytes; 0 for no limit
	// Label marks the job's kind (e.g. homeflare.build): stopped containers
	// carrying it are pruned before each run.
	Label string
}

// RunVolume mounts a named volume, with Podman's options (z relabels it for
// SELinux, shared with other containers; ro).
type RunVolume struct {
	Source, Dest string
	Options      []string
}

// RunOnce runs a container to its end and returns its exit code, then
// removes it. A cancelled ctx stops and removes it.
func (c *Client) RunOnce(ctx context.Context, s RunSpec) (int, error) {
	c.pruneStopped(ctx, s.Label)
	gen := map[string]any{
		"name": s.Name, "image": s.Image, "command": s.Command,
		"labels":   map[string]string{s.Label: "true"},
		"netns":    map[string]string{"nsmode": "bridge"},
		"Networks": map[string]any{s.Network: map[string]any{}},
	}
	if len(s.Entrypoint) > 0 {
		gen["entrypoint"] = s.Entrypoint
	}
	if len(s.Env) > 0 {
		gen["env"] = s.Env
	}
	var named []map[string]any
	for _, v := range s.Volumes {
		opts := v.Options
		if opts == nil {
			opts = []string{}
		}
		named = append(named, map[string]any{"Name": v.Source, "Dest": v.Dest, "Options": opts})
	}
	if len(named) > 0 {
		gen["volumes"] = named
	}
	if s.Memory > 0 {
		gen["resource_limits"] = map[string]any{"memory": map[string]any{"limit": s.Memory}}
	}
	res, err := c.call(ctx, c.http, http.MethodPost, "/containers/create", gen)
	if err != nil {
		return 0, err
	}
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return 0, apiError(res)
	}
	res.Body.Close()
	name := url.PathEscape(s.Name)
	// From here on the container exists: whatever happens, it goes.
	defer func() {
		c2, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if r, err := c.call(c2, c.long(), http.MethodDelete, "/containers/"+name+"?force=true&timeout=10", nil); err == nil {
			r.Body.Close()
		}
	}()
	res, err = c.call(ctx, c.http, http.MethodPost, "/containers/"+name+"/start", nil)
	if err != nil {
		return 0, err
	}
	if res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusNotModified {
		defer res.Body.Close()
		return 0, apiError(res)
	}
	res.Body.Close()
	res, err = c.call(ctx, c.long(), http.MethodPost, "/containers/"+name+"/wait?condition=exited", nil)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, apiError(res)
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 64))
	code, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, fmt.Errorf("podman wait answered %q", b)
	}
	return code, nil
}

// pruneStopped removes stopped containers carrying label: jobs a platform
// left behind when it stopped mid-run. Best effort.
func (c *Client) pruneStopped(ctx context.Context, label string) {
	if label == "" {
		return
	}
	filters := url.QueryEscape(`{"label":["` + label + `"]}`)
	if r, err := c.call(ctx, c.http, http.MethodPost, "/containers/prune?filters="+filters, nil); err == nil {
		r.Body.Close()
	}
}
