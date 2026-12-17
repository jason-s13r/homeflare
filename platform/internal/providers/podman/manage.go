package podman

// Managing containers: Homeflare's container manager creates plain Podman
// containers (not systemd units) labelled homeflare.managed=true, with a
// restart policy so podman-restart.service brings them back at boot, and
// starts, stops and removes them.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ManagedLabel marks containers the manager created and may change.
const ManagedLabel = "homeflare.managed"

// Spec is a container to create.
type Spec struct {
	Name    string            `json:"name"`
	Image   string            `json:"image"`
	Command []string          `json:"command,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Ports   []Port            `json:"ports,omitempty"`   // published on the host
	Volumes []Volume          `json:"volumes,omitempty"` // named volumes or host paths
	// Network is a Podman network to join (default homeflare, so Services
	// and Workers reach it by name).
	Network string `json:"network,omitempty"`
	// Restart is no, on-failure, always or unless-stopped (default always).
	Restart string            `json:"restart,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
}

// Volume mounts a named volume (Source without a slash) or a host path.
type Volume struct {
	Source   string `json:"source"`
	Dest     string `json:"dest"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// long is for requests that can take minutes (pulls, stops).
func (c *Client) long() *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", c.Socket)
	}}}
}

func (c *Client) call(ctx context.Context, client *http.Client, method, path string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://podman/v4.0.0/libpod"+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("podman socket %s: %w", c.Socket, err)
	}
	return res, nil
}

// apiError reads Podman's {"cause", "message", "response"} error body.
func apiError(res *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &e) == nil && e.Message != "" {
		return fmt.Errorf("podman: %s", e.Message)
	}
	return fmt.Errorf("podman: %s %s", res.Status, strings.TrimSpace(string(b)))
}

// Pull fetches an image unless it's already there.
func (c *Client) Pull(ctx context.Context, image string) error {
	res, err := c.call(ctx, c.long(), http.MethodPost, "/images/pull?policy=missing&reference="+url.QueryEscape(image), nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return apiError(res)
	}
	// A stream of JSON progress lines; a failure shows as {"error": ...}.
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var line struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &line) == nil && line.Error != "" {
			return fmt.Errorf("pulling %s: %s", image, line.Error)
		}
	}
	return sc.Err()
}

// Create pulls the image if needed, creates the container and starts it.
func (c *Client) Create(ctx context.Context, s Spec) error {
	if err := c.Pull(ctx, s.Image); err != nil {
		return err
	}
	labels := map[string]string{}
	for k, v := range s.Labels {
		labels[k] = v
	}
	labels[ManagedLabel] = "true"
	restart := s.Restart
	if restart == "" {
		restart = "always"
	}
	network := s.Network
	if network == "" {
		network = "homeflare"
	}
	gen := map[string]any{
		"name": s.Name, "image": s.Image, "labels": labels,
		"restart_policy": restart,
		"netns":          map[string]string{"nsmode": "bridge"},
		"Networks":       map[string]any{network: map[string]any{}},
	}
	if len(s.Command) > 0 {
		gen["command"] = s.Command
	}
	if len(s.Env) > 0 {
		gen["env"] = s.Env
	}
	var ports []map[string]any
	for _, p := range s.Ports {
		proto := p.Protocol
		if proto == "" {
			proto = "tcp"
		}
		ports = append(ports, map[string]any{"container_port": p.Container, "host_port": p.Host, "host_ip": p.HostIP, "protocol": proto})
	}
	if len(ports) > 0 {
		gen["portmappings"] = ports
	}
	var named, binds []map[string]any
	for _, v := range s.Volumes {
		var opts []string
		if v.ReadOnly {
			opts = append(opts, "ro")
		}
		if strings.Contains(v.Source, "/") {
			// SELinux: relabel host paths for this container.
			binds = append(binds, map[string]any{"Type": "bind", "Source": v.Source, "Destination": v.Dest, "Options": append(opts, "Z")})
		} else {
			named = append(named, map[string]any{"Name": v.Source, "Dest": v.Dest, "Options": opts})
		}
	}
	if len(named) > 0 {
		gen["volumes"] = named
	}
	if len(binds) > 0 {
		gen["mounts"] = binds
	}
	res, err := c.call(ctx, c.http, http.MethodPost, "/containers/create", gen)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		return apiError(res)
	}
	return c.Act(ctx, s.Name, "start")
}

// Act runs start, stop or restart on a container.
func (c *Client) Act(ctx context.Context, name, action string) error {
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unknown action %q", action)
	}
	path := "/containers/" + url.PathEscape(name) + "/" + action
	if action != "start" {
		path += "?timeout=30"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := c.call(ctx, c.long(), http.MethodPost, path, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	// 304: already in that state.
	if res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusNotModified && res.StatusCode != http.StatusOK {
		return apiError(res)
	}
	return nil
}

// Remove deletes a container (stopping it first); its volumes stay.
func (c *Client) Remove(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := c.call(ctx, c.long(), http.MethodDelete, "/containers/"+url.PathEscape(name)+"?force=true&timeout=30", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNoContent {
		return apiError(res)
	}
	return nil
}

// PullNewer fetches the image its reference names if the registry has a
// newer one than here (policy=newer), and returns the local image's ID.
func (c *Client) PullNewer(ctx context.Context, image string) (string, error) {
	res, err := c.call(ctx, c.long(), http.MethodPost, "/images/pull?policy=newer&reference="+url.QueryEscape(image), nil)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", apiError(res)
	}
	var id string
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var line struct {
			Error string `json:"error"`
			ID    string `json:"id"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		if line.Error != "" {
			return "", fmt.Errorf("pulling %s: %s", image, line.Error)
		}
		if line.ID != "" {
			id = line.ID
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	if id == "" {
		return c.ImageID(ctx, image)
	}
	return id, nil
}

// ImageID is the ID of the local image a reference names.
func (c *Client) ImageID(ctx context.Context, image string) (string, error) {
	var out struct {
		ID string `json:"Id"`
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/images/"+url.PathEscape(image)+"/json", &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// ImageIDs maps each local image's names (registry/repo:tag) to its ID.
func (c *Client) ImageIDs(ctx context.Context) (map[string]string, error) {
	var raw []struct {
		ID    string   `json:"Id"`
		Names []string `json:"Names"`
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/images/json", &raw); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, im := range raw {
		for _, n := range im.Names {
			out[n] = im.ID
		}
	}
	return out, nil
}
