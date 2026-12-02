// Package podman reads the user's rootless Podman over its REST API socket
// (podman.socket, /run/user/<uid>/podman/podman.sock), to offer containers as
// upstreams for Services.
package podman

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Client talks to the Podman API over a unix socket.
type Client struct {
	Socket string
	http   *http.Client
}

func New(socket string) *Client {
	return &Client{Socket: socket, http: &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}},
	}}
}

// Port is a container port, published on the host or not.
type Port struct {
	Container int    `json:"container_port"`
	Host      int    `json:"host_port,omitempty"`
	HostIP    string `json:"host_ip,omitempty"`
	Protocol  string `json:"protocol"`
}

// Container is a container as the Services picker needs it.
type Container struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Image    string   `json:"image"`
	State    string   `json:"state"`
	Unit     string   `json:"unit,omitempty"` // the systemd unit that runs it (Quadlet, podman generate systemd)
	Pod      string   `json:"pod,omitempty"`
	Networks []string `json:"networks"`
	Ports    []Port   `json:"ports"`
}

// Containers lists the user's containers, running ones first.
func (c *Client) Containers(ctx context.Context) ([]Container, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://podman/v4.0.0/libpod/containers/json?all=true", nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("podman socket %s: %w", c.Socket, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return nil, fmt.Errorf("podman: %s %s", res.Status, strings.TrimSpace(string(b)))
	}
	var raw []struct {
		ID       string            `json:"Id"`
		Names    []string          `json:"Names"`
		Image    string            `json:"Image"`
		State    string            `json:"State"`
		Labels   map[string]string `json:"Labels"`
		PodName  string            `json:"PodName"`
		Networks []string          `json:"Networks"`
		Ports    []struct {
			HostIP        string `json:"host_ip"`
			ContainerPort int    `json:"container_port"`
			HostPort      int    `json:"host_port"`
			Range         int    `json:"range"`
			Protocol      string `json:"protocol"`
		} `json:"Ports"`
		ExposedPorts map[string][]string `json:"ExposedPorts"`
		IsInfra      bool                `json:"IsInfra"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("podman: %w", err)
	}
	out := make([]Container, 0, len(raw))
	for _, r := range raw {
		if r.IsInfra || len(r.Names) == 0 {
			continue
		}
		ct := Container{ID: r.ID, Name: strings.TrimPrefix(r.Names[0], "/"), Image: r.Image, State: r.State, Pod: r.PodName, Networks: r.Networks, Ports: []Port{}}
		if ct.Networks == nil {
			ct.Networks = []string{}
		}
		ct.Unit = r.Labels["PODMAN_SYSTEMD_UNIT"]
		seen := map[int]bool{}
		for _, p := range r.Ports {
			if p.Protocol != "" && p.Protocol != "tcp" {
				continue
			}
			n := max(p.Range, 1)
			for i := range n {
				ct.Ports = append(ct.Ports, Port{Container: p.ContainerPort + i, Host: p.HostPort + i, HostIP: p.HostIP, Protocol: "tcp"})
				seen[p.ContainerPort+i] = true
			}
		}
		// Ports the image exposes but that aren't published are reachable by
		// name from containers on the same network.
		for spec := range r.ExposedPorts {
			var port int
			var proto string
			if _, err := fmt.Sscanf(strings.Replace(spec, "/", " ", 1), "%d %s", &port, &proto); err != nil || proto != "tcp" || seen[port] {
				continue
			}
			ct.Ports = append(ct.Ports, Port{Container: port, Protocol: "tcp"})
		}
		sort.Slice(ct.Ports, func(i, j int) bool { return ct.Ports[i].Container < ct.Ports[j].Container })
		out = append(out, ct)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].State == "running") != (out[j].State == "running") {
			return out[i].State == "running"
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}
