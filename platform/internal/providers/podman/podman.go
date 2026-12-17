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
	"slices"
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
	ImageID  string   `json:"image_id,omitempty"` // the image it was made from, which its tag may no longer name
	State    string   `json:"state"`
	Unit     string   `json:"unit,omitempty"` // the systemd unit that runs it (Quadlet, podman generate systemd)
	Pod      string   `json:"pod,omitempty"`
	Networks []string `json:"networks"`
	Ports    []Port   `json:"ports"`
	// PodPorts is set when Ports and Networks are the pod's: containers in
	// a pod share its network, and the pod's infra container holds them.
	PodPorts bool              `json:"pod_ports,omitempty"`
	Status   string            `json:"status,omitempty"` // Podman's "Up 3 hours", "Exited (0) ..."
	Created  time.Time         `json:"created"`
	Labels   map[string]string `json:"labels,omitempty"`
	Managed  bool              `json:"managed"` // created by Homeflare's container manager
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
		ImageID  string            `json:"ImageID"`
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
		Status       string              `json:"Status"`
		Created      time.Time           `json:"Created"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("podman: %w", err)
	}
	type portSpec struct {
		HostIP        string
		ContainerPort int
		HostPort      int
		Range         int
		Protocol      string
	}
	toPorts := func(published []portSpec, exposed map[string][]string) []Port {
		ports := []Port{}
		seen := map[int]bool{}
		for _, p := range published {
			if p.Protocol != "" && p.Protocol != "tcp" {
				continue
			}
			for i := range max(p.Range, 1) {
				ports = append(ports, Port{Container: p.ContainerPort + i, Host: p.HostPort + i, HostIP: p.HostIP, Protocol: "tcp"})
				seen[p.ContainerPort+i] = true
			}
		}
		// Ports the image exposes but that aren't published are reachable by
		// name from containers on the same network.
		for spec := range exposed {
			var port int
			var proto string
			if _, err := fmt.Sscanf(strings.Replace(spec, "/", " ", 1), "%d %s", &port, &proto); err != nil || proto != "tcp" || seen[port] {
				continue
			}
			ports = append(ports, Port{Container: port, Protocol: "tcp"})
		}
		sort.Slice(ports, func(i, j int) bool { return ports[i].Container < ports[j].Container })
		return ports
	}
	specs := func(r int) []portSpec {
		var out []portSpec
		for _, p := range raw[r].Ports {
			out = append(out, portSpec{p.HostIP, p.ContainerPort, p.HostPort, p.Range, p.Protocol})
		}
		return out
	}

	// A pod's published ports and networks are on its infra container.
	type podNet struct {
		ports    []Port
		networks []string
	}
	pods := map[string]podNet{}
	for i, r := range raw {
		if r.IsInfra && r.PodName != "" {
			pods[r.PodName] = podNet{toPorts(specs(i), r.ExposedPorts), r.Networks}
		}
	}

	out := make([]Container, 0, len(raw))
	for i, r := range raw {
		if r.IsInfra || len(r.Names) == 0 {
			continue
		}
		ct := Container{ID: r.ID, Name: strings.TrimPrefix(r.Names[0], "/"), Image: r.Image, ImageID: r.ImageID, State: r.State, Pod: r.PodName, Networks: r.Networks}
		ct.Unit = r.Labels["PODMAN_SYSTEMD_UNIT"]
		ct.Status, ct.Created, ct.Labels = r.Status, r.Created, r.Labels
		ct.Managed = r.Labels[ManagedLabel] == "true"
		ct.Ports = toPorts(specs(i), r.ExposedPorts)
		if pod, ok := pods[r.PodName]; ok && r.PodName != "" {
			// Members of a pod share its network: its published ports are
			// theirs too (Podman can't say which member listens on which).
			own := map[int]bool{}
			for _, p := range ct.Ports {
				own[p.Container] = true
			}
			for _, p := range pod.ports {
				if !own[p.Container] || p.Host > 0 {
					ct.Ports = slices.DeleteFunc(ct.Ports, func(x Port) bool { return x.Container == p.Container })
					ct.Ports = append(ct.Ports, p)
				}
			}
			sort.Slice(ct.Ports, func(i, j int) bool { return ct.Ports[i].Container < ct.Ports[j].Container })
			if len(ct.Networks) == 0 {
				ct.Networks = pod.networks
			}
			ct.PodPorts = true
		}
		if ct.Networks == nil {
			ct.Networks = []string{}
		}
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
