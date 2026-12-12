package homeflare

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func registerMedia(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/media", d.Require(auth.WorkersScriptsRead, h.getMedia))
}

// mediaView is Media Transformations on this installation: whether the
// service is on and answering, whether celld has the binding, the service's
// settings and counters, and the Workers that bind it.
type mediaView struct {
	Enabled        bool            `json:"enabled"` // HOMEFLARE_MEDIA=on (CELLD_MEDIA_URL set)
	URL            string          `json:"url,omitempty"`
	Reachable      bool            `json:"reachable"`
	Error          string          `json:"error,omitempty"`
	CelldBinding   bool            `json:"celld_binding"` // the runtime's celld has the media binding
	CelldFeatures  []string        `json:"celld_features"`
	Stats          json.RawMessage `json:"stats,omitempty"` // homeflare-media's GET /stats
	Workers        []queueBinding  `json:"workers"`
	ServiceProcess string          `json:"service_process"`
}

func (h *handlers) getMedia(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v := mediaView{
		URL:            os.Getenv("CELLD_MEDIA_URL"),
		CelldFeatures:  []string{},
		Workers:        []queueBinding{},
		ServiceProcess: "container/homeflare-media",
	}
	v.Enabled = v.URL != ""
	if fr, ok := h.d.Runtime.(runtime.FeatureReporter); ok {
		v.CelldFeatures = fr.RuntimeFeatures()
	}
	v.CelldBinding = slices.Contains(v.CelldFeatures, "media")
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			for _, b := range a.Bindings {
				if t, _ := b["type"].(string); t == "media" || t == "images" {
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
		stats, err := mediaStats(ctx, v.URL)
		if err != nil {
			v.Error = err.Error()
		} else {
			v.Reachable, v.Stats = true, stats
		}
	}
	api.OK(w, http.StatusOK, v)
}

func mediaStats(ctx context.Context, base string) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/stats", nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("homeflare-media isn't answering: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK || !json.Valid(body) {
		return nil, fmt.Errorf("homeflare-media answered %s", res.Status)
	}
	return body, nil
}
