package cloudflare

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/telemetry"
)

// `wrangler tail`: create a session, then stream it over a WebSocket.
func registerTails(mux *http.ServeMux, d *api.Deps, h *handlers) {
	tails := prefix + "/accounts/{account_id}/workers/scripts/{script_name}/tails"
	mux.HandleFunc("POST "+tails, d.Require(auth.WorkersScriptsRead, h.createTail))
	mux.HandleFunc("GET "+tails, d.Require(auth.WorkersScriptsRead, h.listTails))
	mux.HandleFunc("DELETE "+tails+"/{id}", d.Require(auth.WorkersScriptsRead, h.deleteTail))
	// The session id in the URL is the credential, as with Cloudflare's tail URLs.
	mux.HandleFunc("GET /homeflare/v1/tail/{id}", func(w http.ResponseWriter, r *http.Request) {
		if d.Telemetry == nil {
			http.NotFound(w, r)
			return
		}
		d.Telemetry.ServeTail(w, r, r.PathValue("id"))
	})
}

func (h *handlers) telemetryOn(w http.ResponseWriter) bool {
	if h.d.Telemetry == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "logs aren't configured on this platform")
		return false
	}
	return true
}

func tailView(t telemetry.Tail, url string) map[string]any {
	return map[string]any{"id": t.ID, "url": url, "expires_at": t.ExpiresAt.UTC().Format(time.RFC3339)}
}

// tailURL is the WebSocket URL for a session, on the host the client used.
func tailURL(r *http.Request, id string) string {
	scheme := "ws"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "wss"
	}
	return scheme + "://" + r.Host + "/homeflare/v1/tail/" + id
}

func (h *handlers) createTail(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok || !h.telemetryOn(w) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	f, err := telemetry.ParseCloudflareFilters(body)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "invalid tail filters: "+err.Error())
		return
	}
	t := h.d.Telemetry.CreateTail(app.Name, f)
	api.OK(w, http.StatusOK, tailView(*t, tailURL(r, t.ID)))
}

func (h *handlers) listTails(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok || !h.telemetryOn(w) {
		return
	}
	out := []map[string]any{}
	for _, t := range h.d.Telemetry.Tails(app.Name) {
		out = append(out, tailView(t, tailURL(r, t.ID)))
	}
	api.OK(w, http.StatusOK, out)
}

func (h *handlers) deleteTail(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok || !h.telemetryOn(w) {
		return
	}
	if !h.d.Telemetry.DeleteTail(app.Name, r.PathValue("id")) {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "tail not found")
		return
	}
	api.OK(w, http.StatusOK, nil)
}
