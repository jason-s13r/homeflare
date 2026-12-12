package homeflare

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func registerBrowser(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/browser", d.Require(auth.WorkersScriptsRead, h.getBrowser))
}

// browserView is Browser Rendering on this installation: whether
// homeflare-browser is on and answering, its sessions, and the Workers
// that bind it.
type browserView struct {
	Enabled        bool            `json:"enabled"` // HOMEFLARE_BROWSER=on (HOMEFLARE_BROWSER_URL set)
	URL            string          `json:"url,omitempty"`
	Reachable      bool            `json:"reachable"`
	Error          string          `json:"error,omitempty"`
	Stats          json.RawMessage `json:"stats,omitempty"` // homeflare-browser's GET /stats
	Workers        []queueBinding  `json:"workers"`
	ServiceProcess string          `json:"service_process"`
}

func (h *handlers) getBrowser(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v := browserView{URL: os.Getenv("HOMEFLARE_BROWSER_URL"), Workers: []queueBinding{}, ServiceProcess: "container/homeflare-browser"}
	v.Enabled = v.URL != ""
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			for _, b := range a.Bindings {
				if t, _ := b["type"].(string); t == "browser" {
					name, _ := b["name"].(string)
					v.Workers = append(v.Workers, queueBinding{App: a.Name, Binding: name})
				}
			}
		}
	})
	sort.Slice(v.Workers, func(i, j int) bool { return v.Workers[i].App < v.Workers[j].App })
	if v.Enabled {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if stats, err := browserStats(ctx, v.URL); err != nil {
			v.Error = err.Error()
		} else {
			v.Reachable, v.Stats = true, stats
		}
	}
	api.OK(w, http.StatusOK, v)
}

func browserStats(ctx context.Context, base string) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/stats", nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("homeflare-browser isn't answering: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK || !json.Valid(body) {
		return nil, fmt.Errorf("homeflare-browser answered %s", res.Status)
	}
	return body, nil
}
