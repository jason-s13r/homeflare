package homeflare

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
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
	Version    string            `json:"version"`
	Celld      celldView         `json:"celld"`
	Changelogs map[string]string `json:"changelogs"` // package → CHANGELOG.md; "" before its first release
}

// changelogDir holds the packages' CHANGELOG.md files, as platform.md and
// dashboard.md; the platform image puts them there.
func changelogDir() string {
	if dir := os.Getenv("HOMEFLARE_CHANGELOG_DIR"); dir != "" {
		return dir
	}
	return "/usr/share/homeflare/changelog"
}

func (h *handlers) about(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	v := aboutView{
		Version:    version.Version,
		Celld:      celldView{Features: []string{}, Image: runtimeImage()},
		Changelogs: map[string]string{},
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
	for _, pkg := range []string{"platform", "dashboard"} {
		b, _ := os.ReadFile(filepath.Join(changelogDir(), pkg+".md"))
		v.Changelogs[pkg] = string(b)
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
