package homeflare

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/version"
)

// runtimeImage is the image every homeflare-runtime@ unit runs: the release's
// from GHCR, or one built here (install.sh sets HOMEFLARE_RUNTIME_IMAGE).
func runtimeImage() string {
	if v := os.Getenv("HOMEFLARE_RUNTIME_IMAGE"); v != "" {
		return v
	}
	return "localhost/homeflare-runtime:latest"
}

func registerAbout(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/about", d.Require(auth.UserRead, h.about))
}

// celldView is the celld the runtimes run: its version and features from
// `celld --version`, and where it came from, from its image's labels.
type celldView struct {
	Version  string   `json:"version,omitempty"`
	Features []string `json:"features"`
	Image    string   `json:"image"`
	Source   string   `json:"source,omitempty"`   // org.opencontainers.image.source
	Revision string   `json:"revision,omitempty"` // org.opencontainers.image.revision
	Error    string   `json:"error,omitempty"`    // the image couldn't be read
}

type aboutView struct {
	Version   string    `json:"version"`
	Celld     celldView `json:"celld"`
	Changelog string    `json:"changelog"` // Homeflare's CHANGELOG.md; "" when the image has none
}

// changelogPath is Homeflare's CHANGELOG.md; the platform image puts it there.
func changelogPath() string {
	if p := os.Getenv("HOMEFLARE_CHANGELOG"); p != "" {
		return p
	}
	return "/usr/share/homeflare/CHANGELOG.md"
}

func (h *handlers) about(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v := aboutView{
		Version: version.Version,
		Celld:   celldView{Features: []string{}, Image: runtimeImage()},
	}
	if vr, ok := h.d.Runtime.(runtime.VersionReporter); ok {
		v.Celld.Version = vr.RuntimeVersion()
	}
	if fr, ok := h.d.Runtime.(runtime.FeatureReporter); ok {
		v.Celld.Features = fr.RuntimeFeatures()
	}
	if h.d.Podman != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		labels, err := h.d.Podman.ImageLabels(ctx, runtimeImage())
		cancel()
		if err != nil {
			v.Celld.Error = err.Error()
		}
		// homeflare.celld.*: where celld came from. A published
		// homeflare-celld image's OCI source names Homeflare (GHCR links
		// the package to it), so these come first.
		v.Celld.Source = firstLabel(labels, "homeflare.celld.source", "org.opencontainers.image.source")
		v.Celld.Revision = firstLabel(labels, "homeflare.celld.revision", "org.opencontainers.image.revision")
		if v.Celld.Version == "" {
			v.Celld.Version = labels["org.opencontainers.image.version"]
		}
	}
	if b, err := os.ReadFile(changelogPath()); err == nil {
		v.Changelog = string(b)
	}
	api.OK(w, http.StatusOK, v)
}

// firstLabel is the first of keys that labels has.
func firstLabel(labels map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := labels[k]; v != "" {
			return v
		}
	}
	return ""
}
