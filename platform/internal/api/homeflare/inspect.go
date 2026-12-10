package homeflare

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/podman"
	"github.com/jason-s13r/homeflare/platform/internal/providers/systemdbus"
	"github.com/jason-s13r/homeflare/platform/internal/resources"
)

// processInspect is a process at a glance, for its Overview: the container
// (image, mounts, ports, pod), the systemd unit running it, and the Quadlet
// file the unit was generated from. Values that may be secret are redacted.
type processInspect struct {
	Container *podman.ContainerInfo `json:"container,omitempty"`
	Unit      *systemdbus.UnitInfo  `json:"unit,omitempty"`
	Quadlet   *quadletFile          `json:"quadlet,omitempty"`
	Errors    map[string]string     `json:"errors,omitempty"`
}

type quadletFile struct {
	Path string `json:"path"`
	Text string `json:"text,omitempty"` // when the platform can read it
}

// GET /processes/{kind}/{name}/inspect
func (h *handlers) processInspect(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	kind, name, ok := h.process(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out := processInspect{Errors: map[string]string{}}
	container, unit := "", ""
	switch kind {
	case resources.Container:
		container = name
	case resources.Unit:
		unit = name
		// A Quadlet unit runs a container: find it by its unit label.
		if h.d.Podman != nil {
			if cs, err := h.d.Podman.Containers(ctx); err == nil {
				for _, c := range cs {
					if c.Unit == unit {
						container = c.Name
					}
				}
			}
		}
	}
	if container != "" && h.d.Podman != nil {
		if c, err := h.d.Podman.Inspect(ctx, container); err != nil {
			out.Errors["container"] = err.Error()
		} else {
			out.Container = &c
			if unit == "" {
				unit = c.Unit
			}
		}
	}
	if unit != "" {
		if u, err := systemdbus.Inspect(ctx, unit); err != nil {
			out.Errors["unit"] = err.Error()
		} else {
			for i, e := range u.ExecStart {
				u.ExecStart[i] = redactArgs(e)
			}
			out.Unit = &u
			if q := readQuadlet(u.Source); q != nil {
				out.Quadlet = q
			}
		}
	}
	if len(out.Errors) == 0 {
		out.Errors = nil
	}
	api.OK(w, http.StatusOK, out)
}

var (
	reEnvArg  = regexp.MustCompile(`((?:--env|-e)[ =])([A-Za-z_][A-Za-z0-9_]*)=\S*`)
	reEnvLine = regexp.MustCompile(`(?m)^(\s*Environment\s*=\s*)(.*)$`)
	reEnvPair = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)=("[^"]*"|\S*)`)
)

// redactArgs hides the values of --env K=V arguments.
func redactArgs(s string) string {
	return reEnvArg.ReplaceAllString(s, "${1}${2}=…")
}

// readQuadlet names the Quadlet file a unit was generated from and, when
// it's in the part of the Quadlet directory mounted into the platform
// (~/.config/containers/systemd/homeflare), reads it, with Environment=
// values hidden.
func readQuadlet(source string) *quadletFile {
	const marker = "/.config/containers/systemd/"
	i := strings.Index(source, marker)
	if i < 0 {
		return nil
	}
	q := &quadletFile{Path: source}
	dir := os.Getenv("HOMEFLARE_QUADLET_DIR")
	rel, ok := strings.CutPrefix(filepath.Clean(source[i+len(marker):]), "homeflare/")
	if dir == "" || !ok || strings.HasPrefix(rel, "..") {
		return q
	}
	b, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil || len(b) > 256<<10 {
		return q
	}
	q.Text = reEnvLine.ReplaceAllStringFunc(string(b), func(line string) string {
		m := reEnvLine.FindStringSubmatch(line)
		return m[1] + reEnvPair.ReplaceAllString(m[2], "${1}=…")
	})
	return q
}
