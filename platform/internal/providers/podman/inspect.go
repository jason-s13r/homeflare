package podman

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// ContainerInfo is what a container is made of: its image and command, the
// storage mounted in it, its ports and networks, and its pod. Environment
// values are left out (they hold secrets); only the names are kept.
type ContainerInfo struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Image     string            `json:"image"`
	Command   []string          `json:"command,omitempty"`
	State     string            `json:"state"`
	Health    string            `json:"health,omitempty"`
	StartedAt string            `json:"started_at,omitempty"`
	Restarts  int               `json:"restarts"`
	Restart   string            `json:"restart_policy,omitempty"`
	Env       []string          `json:"env"` // names only
	Mounts    []Mount           `json:"mounts"`
	Ports     []ContainerPort   `json:"ports"`
	Networks  []Network         `json:"networks"`
	Pod       *Pod              `json:"pod,omitempty"`
	Unit      string            `json:"unit,omitempty"` // the systemd unit running it (Quadlet)
	Labels    map[string]string `json:"labels,omitempty"`
}

type Mount struct {
	Type        string `json:"type"` // bind | volume | tmpfs
	Name        string `json:"name,omitempty"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	ReadWrite   bool   `json:"rw"`
}

type ContainerPort struct {
	ContainerPort string `json:"container_port"` // "8080/tcp"
	HostIP        string `json:"host_ip,omitempty"`
	HostPort      string `json:"host_port"`
}

type Network struct {
	Name    string   `json:"name"`
	IP      string   `json:"ip,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
}

type Pod struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Containers []string `json:"containers"`
}

// Inspect describes one container, by name or id.
func (c *Client) Inspect(ctx context.Context, name string) (ContainerInfo, error) {
	var raw struct {
		ID           string `json:"Id"`
		Name         string
		ImageName    string
		Pod          string
		RestartCount int
		State        struct {
			Status    string
			StartedAt string
			Health    *struct{ Status string }
		}
		Config struct {
			Env        []string
			Cmd        []string
			Entrypoint any
			Labels     map[string]string
		}
		HostConfig struct {
			RestartPolicy struct{ Name string }
		}
		Mounts []struct {
			Type, Name, Source, Destination string
			RW                              bool
		}
		NetworkSettings struct {
			Ports    map[string][]struct{ HostIP, HostPort string }
			Networks map[string]struct {
				IPAddress string
				Aliases   []string
			}
		}
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/containers/"+url.PathEscape(name)+"/json", &raw); err != nil {
		return ContainerInfo{}, err
	}
	out := ContainerInfo{
		ID: raw.ID, Name: raw.Name, Image: raw.ImageName, Command: raw.Config.Cmd, State: raw.State.Status,
		StartedAt: raw.State.StartedAt, Restarts: raw.RestartCount, Restart: raw.HostConfig.RestartPolicy.Name,
		Env: []string{}, Mounts: []Mount{}, Ports: []ContainerPort{}, Networks: []Network{},
		Unit: raw.Config.Labels["PODMAN_SYSTEMD_UNIT"],
	}
	if raw.State.Health != nil {
		out.Health = raw.State.Health.Status
	}
	for _, e := range raw.Config.Env {
		k, _, _ := strings.Cut(e, "=")
		switch k {
		case "PATH", "HOME", "HOSTNAME", "TERM", "container":
			continue // set by Podman or the image, not by whoever runs it
		}
		out.Env = append(out.Env, k)
	}
	sort.Strings(out.Env)
	for _, m := range raw.Mounts {
		out.Mounts = append(out.Mounts, Mount{Type: m.Type, Name: m.Name, Source: m.Source, Destination: m.Destination, ReadWrite: m.RW})
	}
	sort.Slice(out.Mounts, func(i, j int) bool { return out.Mounts[i].Destination < out.Mounts[j].Destination })
	for p, binds := range raw.NetworkSettings.Ports {
		for _, b := range binds {
			out.Ports = append(out.Ports, ContainerPort{ContainerPort: p, HostIP: b.HostIP, HostPort: b.HostPort})
		}
	}
	sort.Slice(out.Ports, func(i, j int) bool { return out.Ports[i].ContainerPort < out.Ports[j].ContainerPort })
	for n, v := range raw.NetworkSettings.Networks {
		out.Networks = append(out.Networks, Network{Name: n, IP: v.IPAddress, Aliases: v.Aliases})
	}
	sort.Slice(out.Networks, func(i, j int) bool { return out.Networks[i].Name < out.Networks[j].Name })
	// Labels worth showing: the image's and Homeflare's, not Podman's bookkeeping.
	for k, v := range raw.Config.Labels {
		if strings.HasPrefix(k, "PODMAN_") || strings.HasPrefix(k, "io.podman.") || strings.HasPrefix(k, "io.containers.") {
			continue
		}
		if out.Labels == nil {
			out.Labels = map[string]string{}
		}
		out.Labels[k] = v
	}
	if raw.Pod != "" {
		var pod struct {
			ID         string `json:"Id"`
			Name       string
			Containers []struct{ Name string }
		}
		if err := c.getJSON(ctx, "/v4.0.0/libpod/pods/"+url.PathEscape(raw.Pod)+"/json", &pod); err == nil {
			p := &Pod{ID: pod.ID, Name: pod.Name}
			for _, x := range pod.Containers {
				p.Containers = append(p.Containers, x.Name)
			}
			sort.Strings(p.Containers)
			out.Pod = p
		}
	}
	return out, nil
}

// QuadletFile returns the text of a Quadlet file (its name, like
// media.pod), from Podman's quadlet API (Podman 5.6 and later).
func (c *Client) QuadletFile(ctx context.Context, name string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://podman/v5.0.0/libpod/quadlets/"+url.PathEscape(name)+"/file", nil)
	if err != nil {
		return "", err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("podman socket %s: %w", c.Socket, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 256<<10+1))
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("podman: %s %s", res.Status, strings.TrimSpace(string(b[:min(len(b), 300)])))
	}
	if len(b) > 256<<10 {
		return "", fmt.Errorf("quadlet file %s is too big to show", name)
	}
	return string(b), nil
}

// Quadlet is one of the user's Quadlet files, as Podman reports it: App is
// the folder it's in under the Quadlet directory (an application's files
// kept together), Pod the .pod file a container joins.
type Quadlet struct {
	Name   string `json:"name"`   // e.g. money-app.container
	Unit   string `json:"unit"`   // money-app.service
	Path   string `json:"path"`   // where it is on disk
	Status string `json:"status"` // active/running, inactive/dead, Not loaded, ...
	App    string `json:"app,omitempty"`
	Pod    string `json:"pod,omitempty"`
}

// Quadlets lists the user's Quadlet files (Podman 5.6 and later).
func (c *Client) Quadlets(ctx context.Context) ([]Quadlet, error) {
	var raw []struct {
		Name, UnitName, Path, Status, App, Pod string
	}
	if err := c.getJSON(ctx, "/v5.0.0/libpod/quadlets/json", &raw); err != nil {
		return nil, err
	}
	out := make([]Quadlet, 0, len(raw))
	for _, q := range raw {
		out = append(out, Quadlet{Name: q.Name, Unit: q.UnitName, Path: q.Path, Status: q.Status, App: q.App, Pod: q.Pod})
	}
	return out, nil
}

// DiskUsage is Podman's `system df`: what images, containers and volumes
// take on disk.
type DiskUsage struct {
	ImagesSize int64           `json:"images_size"` // on disk, shared layers counted once
	Images     []DiskImage     `json:"images"`
	Containers []DiskContainer `json:"containers"`
	Volumes    []DiskVolume    `json:"volumes"`
}

type DiskImage struct {
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	ID         string `json:"id"`
	Size       int64  `json:"size"`
	UniqueSize int64  `json:"unique_size"` // only this image's layers
	Containers int    `json:"containers"`
}

type DiskContainer struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`    // image and writable layer
	RWSize int64  `json:"rw_size"` // what the container wrote
	Status string `json:"status"`
}

type DiskVolume struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Links int    `json:"links"` // containers using it
}

// DiskUsage runs Podman's system df (a few seconds on a busy machine).
func (c *Client) DiskUsage(ctx context.Context) (DiskUsage, error) {
	var raw struct {
		ImagesSize int64
		Images     []struct {
			Repository, Tag, ImageID string
			Size, UniqueSize         int64
			Containers               int
		}
		Containers []struct {
			Names        string
			Size, RWSize int64
			Status       string
		}
		Volumes []struct {
			VolumeName string
			Size       int64
			Links      int
		}
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/system/df", &raw); err != nil {
		return DiskUsage{}, err
	}
	out := DiskUsage{ImagesSize: raw.ImagesSize}
	for _, i := range raw.Images {
		out.Images = append(out.Images, DiskImage{i.Repository, i.Tag, i.ImageID, i.Size, i.UniqueSize, i.Containers})
	}
	for _, c := range raw.Containers {
		out.Containers = append(out.Containers, DiskContainer{c.Names, c.Size, c.RWSize, c.Status})
	}
	for _, v := range raw.Volumes {
		out.Volumes = append(out.Volumes, DiskVolume{v.VolumeName, v.Size, v.Links})
	}
	return out, nil
}
