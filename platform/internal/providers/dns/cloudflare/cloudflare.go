// Package cloudflare manages DNS records through Cloudflare's API.
// Records Homeflare creates carry a comment so it never touches others.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/dns"
)

// Comment marks records Homeflare manages.
const Comment = "Managed by Homeflare"

type Client struct {
	Token   string
	BaseURL string // default https://api.cloudflare.com/client/v4
	HTTP    *http.Client
}

var _ dns.DNS = (*Client)(nil)

type apiRecord struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
	TTL     int    `json:"ttl"`
	Comment string `json:"comment,omitempty"`
}

func (c *Client) Upsert(ctx context.Context, rec dns.Record, prev *dns.Ref) (dns.Ref, error) {
	zone, zoneName, err := c.zoneFor(ctx, rec.Name)
	if err != nil {
		return dns.Ref{}, err
	}
	existing, err := c.records(ctx, zone, rec.Name)
	if err != nil {
		return dns.Ref{}, err
	}
	body := apiRecord{Name: rec.Name, Type: rec.Type, Content: rec.Content, Proxied: rec.Proxied, TTL: 1, Comment: Comment}

	var ours *apiRecord
	for i := range existing {
		r := &existing[i]
		mine := r.Comment == Comment || (prev != nil && r.ID == prev.ID)
		if !mine {
			return dns.Ref{}, fmt.Errorf("%s (%s %s)", dns.ErrConflict, r.Type, r.Name)
		}
		if ours == nil && r.Type == rec.Type {
			ours = r
			continue
		}
		// Ours but the wrong type (exposure changed) or a duplicate: remove it.
		if err := c.do(ctx, http.MethodDelete, "/zones/"+zone+"/dns_records/"+r.ID, nil, nil); err != nil {
			return dns.Ref{}, err
		}
	}
	var out apiRecord
	if ours != nil {
		err = c.do(ctx, http.MethodPut, "/zones/"+zone+"/dns_records/"+ours.ID, body, &out)
	} else {
		err = c.do(ctx, http.MethodPost, "/zones/"+zone+"/dns_records", body, &out)
	}
	if err != nil {
		return dns.Ref{}, err
	}
	return dns.Ref{ZoneID: zone, ZoneName: zoneName, ID: out.ID}, nil
}

func (c *Client) Delete(ctx context.Context, ref dns.Ref) error {
	if ref.ID == "" || ref.ZoneID == "" {
		return nil
	}
	err := c.do(ctx, http.MethodDelete, "/zones/"+ref.ZoneID+"/dns_records/"+ref.ID, nil, nil)
	if apiErr, ok := err.(*apiError); ok && apiErr.Status == http.StatusNotFound {
		return nil // already gone
	}
	return err
}

// zoneFor finds the most specific zone covering name (sub.example.co.nz →
// tries sub.example.co.nz, example.co.nz, co.nz).
func (c *Client) zoneFor(ctx context.Context, name string) (id, zoneName string, err error) {
	labels := strings.Split(name, ".")
	for i := 0; i < len(labels)-1; i++ {
		candidate := strings.Join(labels[i:], ".")
		var zones []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := c.do(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(candidate), nil, &zones); err != nil {
			return "", "", err
		}
		if len(zones) > 0 {
			return zones[0].ID, zones[0].Name, nil
		}
	}
	return "", "", fmt.Errorf("%w: %s", dns.ErrNoZone, name)
}

func (c *Client) records(ctx context.Context, zone, name string) ([]apiRecord, error) {
	var out []apiRecord
	err := c.do(ctx, http.MethodGet, "/zones/"+zone+"/dns_records?name="+url.QueryEscape(name), nil, &out)
	return out, err
}

type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("cloudflare API: %s (HTTP %d)", e.Msg, e.Status)
}

func (c *Client) do(ctx context.Context, method, path string, body, result any) error {
	base := c.BaseURL
	if base == "" {
		base = "https://api.cloudflare.com/client/v4"
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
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
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 10<<20)).Decode(&env); err != nil {
		return &apiError{Status: res.StatusCode, Msg: "unreadable response"}
	}
	if !env.Success || res.StatusCode >= 300 {
		msgs := make([]string, 0, len(env.Errors))
		for _, e := range env.Errors {
			msgs = append(msgs, fmt.Sprintf("%s (%d)", e.Message, e.Code))
		}
		return &apiError{Status: res.StatusCode, Msg: strings.Join(msgs, "; ")}
	}
	if result != nil && len(env.Result) > 0 {
		return json.Unmarshal(env.Result, result)
	}
	return nil
}

// Zone is a domain in the Cloudflare account.
type Zone struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Status      string   `json:"status"` // active | pending | …
	NameServers []string `json:"name_servers,omitempty"`
}

// Zones lists the domains the token can read (Zone → Zone → Read). A token
// scoped to some zones sees only those.
func (c *Client) Zones(ctx context.Context) ([]Zone, error) {
	var out []Zone
	for page := 1; page <= 20; page++ {
		var batch []Zone
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/zones?per_page=50&page=%d", page), nil, &batch); err != nil {
			return nil, err
		}
		out = append(out, batch...)
		if len(batch) < 50 {
			break
		}
	}
	return out, nil
}
