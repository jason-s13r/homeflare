package aigw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// cloudflare runs the model on Cloudflare Workers AI's REST API, which
// takes and answers Workers AI's own shapes: results are unwrapped, streams
// and bytes passed on.
func (g *Gateway) cloudflare(ctx context.Context, t target, in map[string]any, o *writer) (result, error) {
	if t.Provider.AccountID == "" {
		return result{}, fail(http.StatusServiceUnavailable, 5016, "the provider %s needs a Cloudflare account ID", t.Provider.ID)
	}
	res, err := g.post(ctx, t, "/run/"+t.Model, in, nil)
	if err != nil {
		return result{}, err
	}
	defer res.Body.Close()
	ct := res.Header.Get("Content-Type")
	switch {
	case strings.HasPrefix(ct, "application/json"):
		var out struct {
			Result  json.RawMessage `json:"result"`
			Success bool            `json:"success"`
			Errors  []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			return result{}, fail(http.StatusBadGateway, 3001, "%s answered something that isn't JSON: %v", t.Provider.ID, err)
		}
		if !out.Success && len(out.Errors) > 0 {
			return result{}, fail(http.StatusBadGateway, 3001, "%s (%s): %s", t.Provider.ID, t.Model, out.Errors[0].Message)
		}
		var r result
		var u struct {
			Usage struct {
				Prompt     int `json:"prompt_tokens"`
				Completion int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(out.Result, &u) == nil {
			r = result{In: u.Usage.Prompt, Out: u.Usage.Completion}
		}
		return r, o.bytes("application/json", out.Result)
	case strings.HasPrefix(ct, "text/event-stream"):
		o.call.wrote = true
		o.w.Header().Set("Content-Type", ct)
		buf := make([]byte, 32<<10)
		for {
			n, rerr := res.Body.Read(buf)
			if n > 0 {
				if _, err := o.w.Write(buf[:n]); err != nil {
					return result{}, err
				}
				if f, ok := o.w.(http.Flusher); ok {
					f.Flush()
				}
			}
			if rerr == io.EOF {
				return result{}, nil
			}
			if rerr != nil {
				return result{}, rerr
			}
		}
	default:
		b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
		if err != nil {
			return result{}, err
		}
		return result{}, o.bytes(ct, b)
	}
}

// ProviderModels lists the models a provider offers, for picking one on
// the AI page.
func (g *Gateway) ProviderModels(ctx context.Context, p store.AIProvider, key string) ([]string, error) {
	t := target{Provider: p, Key: key}
	if t.Provider.BaseURL == "" {
		t.Provider.BaseURL = DefaultBaseURL(p.Kind, p.AccountID)
	}
	t.Provider.BaseURL = strings.TrimRight(t.Provider.BaseURL, "/")
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	path := "/models"
	if p.Kind == KindCloudflare {
		path = "/models/search?" + url.Values{"per_page": {"1000"}}.Encode()
	} else if p.Kind == KindAnthropic {
		path = "/models?limit=1000"
	}
	res, err := g.send(ctx, t, "GET", path, nil, "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Result []struct {
			Name string `json:"name"`
		} `json:"result"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("%s answered something that isn't a model list: %w", p.ID, err)
	}
	names := []string{}
	for _, d := range out.Data {
		names = append(names, d.ID)
	}
	for _, r := range out.Result {
		names = append(names, r.Name)
	}
	sort.Strings(names)
	return names, nil
}

// Key reads a provider's key.
func (g *Gateway) Key(p store.AIProvider) (string, error) {
	if p.Key == nil {
		return "", nil
	}
	return g.Cipher.Open(store.AIKeySealApp, p.ID, p.Key.Ciphertext)
}
