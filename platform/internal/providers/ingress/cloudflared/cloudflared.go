// Package cloudflared routes public hostnames through a remotely managed
// Cloudflare Tunnel: it rewrites the tunnel's ingress rules (all hostnames →
// Caddy's :8000 site) and points DNS at <tunnel-id>.cfargotunnel.com.
//
// Homeflare owns the tunnel's ingress list: rules added by hand in the
// Cloudflare dashboard are replaced.
package cloudflared

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/ingress"
)

type Tunnel struct {
	AccountID string
	TunnelID  string
	APIToken  string // needs Account → Cloudflare Tunnel → Edit
	Service   string // origin for every hostname, default http://localhost:8000 (Caddy, in the same pod)
	BaseURL   string // default https://api.cloudflare.com/client/v4
	HTTP      *http.Client
}

var _ ingress.Ingress = (*Tunnel)(nil)

// FromToken reads the account and tunnel IDs from a tunnel token (base64
// JSON {"a": account, "t": tunnel, "s": secret}).
func FromToken(token, apiToken string) (*Tunnel, error) {
	raw := strings.TrimSpace(token)
	var b []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err = enc.DecodeString(raw); err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("TUNNEL_TOKEN isn't a tunnel token: %w", err)
	}
	var t struct {
		A string `json:"a"`
		T string `json:"t"`
	}
	if err := json.Unmarshal(b, &t); err != nil || t.A == "" || t.T == "" {
		return nil, fmt.Errorf("TUNNEL_TOKEN isn't a tunnel token")
	}
	return &Tunnel{AccountID: t.A, TunnelID: t.T, APIToken: apiToken}, nil
}

func (t *Tunnel) Target() (string, string, bool) {
	return "CNAME", t.TunnelID + ".cfargotunnel.com", true
}

func (t *Tunnel) SetHostnames(ctx context.Context, hosts []string) error {
	sorted := append([]string(nil), hosts...)
	sort.Strings(sorted)
	service := t.Service
	if service == "" {
		service = "http://localhost:8000"
	}
	type rule struct {
		Hostname string `json:"hostname,omitempty"`
		Service  string `json:"service"`
	}
	rules := make([]rule, 0, len(sorted)+1)
	for _, h := range sorted {
		rules = append(rules, rule{Hostname: h, Service: service})
	}
	rules = append(rules, rule{Service: "http_status:404"}) // required catch-all
	body, _ := json.Marshal(map[string]any{"config": map[string]any{"ingress": rules}})

	base := t.BaseURL
	if base == "" {
		base = "https://api.cloudflare.com/client/v4"
	}
	url := fmt.Sprintf("%s/accounts/%s/cfd_tunnel/%s/configurations", strings.TrimRight(base, "/"), t.AccountID, t.TunnelID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t.APIToken)
	req.Header.Set("Content-Type", "application/json")
	hc := t.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var env struct {
		Success bool `json:"success"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&env)
	if !env.Success || res.StatusCode >= 300 {
		msgs := []string{}
		for _, e := range env.Errors {
			msgs = append(msgs, e.Message)
		}
		return fmt.Errorf("update tunnel ingress: HTTP %d %s", res.StatusCode, strings.Join(msgs, "; "))
	}
	return nil
}
