package podman

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// send makes a libpod API call with an optional JSON body; any status from
// 200 to 299 is success.
func (c *Client) send(ctx context.Context, method, path string, body any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://podman"+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("podman socket %s: %w", c.Socket, err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("podman: %s %s", res.Status, strings.TrimSpace(string(b)))
	}
	return nil
}

// Networks lists the names of networks whose name starts with prefix.
func (c *Client) Networks(ctx context.Context, prefix string) ([]string, error) {
	var raw []struct {
		Name string `json:"name"`
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/networks/json", &raw); err != nil {
		return nil, err
	}
	var out []string
	for _, n := range raw {
		if strings.HasPrefix(n.Name, prefix) {
			out = append(out, n.Name)
		}
	}
	return out, nil
}

// PodInfra returns the ID of a pod's infra container, which holds the
// pod's network namespace: joining it to a network joins the whole pod.
func (c *Client) PodInfra(ctx context.Context, pod string) (string, error) {
	var raw struct {
		InfraContainerID string `json:"InfraContainerID"`
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/pods/"+url.PathEscape(pod)+"/json", &raw); err != nil {
		return "", err
	}
	if raw.InfraContainerID == "" {
		return "", fmt.Errorf("pod %s has no infra container", pod)
	}
	return raw.InfraContainerID, nil
}

// onNetworks names the networks a container is on.
func (c *Client) onNetworks(ctx context.Context, container string) (map[string]bool, error) {
	var raw struct {
		NetworkSettings struct {
			Networks map[string]json.RawMessage `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/containers/"+url.PathEscape(container)+"/json", &raw); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for n := range raw.NetworkSettings.Networks {
		out[n] = true
	}
	return out, nil
}

// Join connects a running container to a network, reachable there as
// alias, unless it's already on it. It reports whether it connected it.
func (c *Client) Join(ctx context.Context, network, container, alias string) (bool, error) {
	on, err := c.onNetworks(ctx, container)
	if err != nil {
		return false, err
	}
	if on[network] {
		return false, nil
	}
	body := map[string]any{"container": container}
	if alias != "" {
		body["aliases"] = []string{alias}
	}
	if err := c.send(ctx, http.MethodPost, "/v4.0.0/libpod/networks/"+url.PathEscape(network)+"/connect", body); err != nil {
		// Another join (the startup pass and the rejoin loop) got there first.
		if strings.Contains(err.Error(), "already connected") {
			return false, nil
		}
		return false, fmt.Errorf("connect %s to %s: %w", container, network, err)
	}
	return true, nil
}

// Leave disconnects a container from a network, if it's on it.
func (c *Client) Leave(ctx context.Context, network, container string) error {
	on, err := c.onNetworks(ctx, container)
	if err != nil || !on[network] {
		return err
	}
	return c.send(ctx, http.MethodPost, "/v4.0.0/libpod/networks/"+url.PathEscape(network)+"/disconnect", map[string]any{"Container": container})
}

// RemoveNetwork removes a network no container uses any more. It never
// forces: Podman's force would remove the containers on it too.
func (c *Client) RemoveNetwork(ctx context.Context, network string) error {
	return c.send(ctx, http.MethodDelete, "/v4.0.0/libpod/networks/"+url.PathEscape(network), nil)
}

// RemoveVolume removes a volume no container uses. A missing volume is fine.
func (c *Client) RemoveVolume(ctx context.Context, name string) error {
	err := c.send(ctx, http.MethodDelete, "/v4.0.0/libpod/volumes/"+url.PathEscape(name), nil)
	if err != nil && strings.Contains(err.Error(), "404") {
		return nil
	}
	return err
}

// PodUnit names the systemd unit that runs a pod (a Quadlet .pod file's
// unit), from its infra container's label, or "" when nothing runs it.
func (c *Client) PodUnit(ctx context.Context, pod string) (string, error) {
	infra, err := c.PodInfra(ctx, pod)
	if err != nil {
		return "", err
	}
	var raw struct {
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := c.getJSON(ctx, "/v4.0.0/libpod/containers/"+url.PathEscape(infra)+"/json", &raw); err != nil {
		return "", err
	}
	return raw.Config.Labels["PODMAN_SYSTEMD_UNIT"], nil
}
