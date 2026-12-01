// Package homeflare serves Homeflare's own routes under /homeflare/v1: setup,
// apps and deployments, and later nodes, builds and telemetry. They use the
// same tokens and envelope as the Cloudflare-compatible API.
package homeflare

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

const prefix = "/homeflare/v1"

// Reserved app names: hostnames the platform itself uses.
var reserved = map[string]bool{"api": true, "dash": true}

// MaxUpload caps a project upload (compressed).
const MaxUpload = 200 << 20

func Register(mux *http.ServeMux, d *api.Deps) {
	h := &handlers{d}
	mux.HandleFunc("POST "+prefix+"/setup", h.setup)
	mux.HandleFunc("GET "+prefix+"/apps", d.Require(auth.WorkersScriptsRead, h.listApps))
	mux.HandleFunc("GET "+prefix+"/apps/{app}", d.Require(auth.WorkersScriptsRead, h.getApp))
	mux.HandleFunc("POST "+prefix+"/apps/{app}/deployments", d.Require(auth.WorkersScriptsEdit, h.deploy))
	mux.HandleFunc(prefix+"/", func(w http.ResponseWriter, r *http.Request) {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "No route for that URI")
	})
}

type handlers struct{ d *api.Deps }

type setupRequest struct {
	SetupToken string `json:"setup_token"`
	Username   string `json:"username"`
	Email      string `json:"email"`
}

// setup creates the first user and an admin API token, using the one-time
// setup token printed in the platform's log.
func (h *handlers) setup(w http.ResponseWriter, r *http.Request) {
	var req setupRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if req.Username == "" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "username is required")
		return
	}
	secret := auth.NewSecret()
	now := h.d.Now()
	var user store.User
	var tok store.Token
	err := h.d.Store.Update(func(st *store.State) error {
		if len(st.Users) > 0 || st.SetupHash == "" {
			return errAlreadySetUp
		}
		if auth.Hash(req.SetupToken) != st.SetupHash {
			return errBadSetupToken
		}
		user = store.User{ID: auth.NewID(), Username: req.Username, Email: req.Email, CreatedOn: now}
		tok = store.Token{
			ID: auth.NewID(), UserID: user.ID, Name: "Homeflare admin (setup)", Hash: auth.Hash(secret),
			Status: "active", IssuedOn: now, ModifiedOn: now,
			Policies: []store.Policy{{
				ID: auth.NewID(), Effect: "allow",
				Resources:        map[string]string{"com.cloudflare.api.account." + st.Account.ID: "*", "com.cloudflare.api.user." + user.ID: "*"},
				PermissionGroups: []store.PermissionRef{{ID: auth.AdminGroupID, Name: "Homeflare Admin"}},
			}},
		}
		st.Users = append(st.Users, user)
		st.Tokens = append(st.Tokens, tok)
		st.SetupHash = ""
		return nil
	})
	switch {
	case errors.Is(err, errAlreadySetUp):
		api.Fail(w, http.StatusConflict, api.CodeConflict, "Homeflare is already set up")
		return
	case errors.Is(err, errBadSetupToken):
		api.Fail(w, http.StatusForbidden, api.CodeAuthError, "Invalid setup token")
		return
	case err != nil:
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, map[string]any{
		"user":  user,
		"token": map[string]any{"id": tok.ID, "name": tok.Name, "value": secret},
	})
}

var (
	errAlreadySetUp  = errors.New("already set up")
	errBadSetupToken = errors.New("bad setup token")
)

type appView struct {
	store.App
	URL     string             `json:"url"`
	Runtime *runtime.AppStatus `json:"runtime,omitempty"`
}

func (h *handlers) appView(r *http.Request, a store.App) appView {
	v := appView{App: a, URL: "https://" + a.Name + "." + h.d.Config.Domain}
	if st, err := h.d.Runtime.Status(r.Context(), a.Name); err == nil {
		v.Runtime = &st
	}
	return v
}

func (h *handlers) listApps(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var apps []store.App
	h.d.Store.View(func(st store.State) { apps = st.Apps })
	out := make([]appView, 0, len(apps))
	for _, a := range apps {
		out = append(out, h.appView(r, a))
	}
	api.List(w, out)
}

func (h *handlers) getApp(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	name := r.PathValue("app")
	var app *store.App
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			if a.Name == name {
				app = &a
			}
		}
	})
	if app == nil {
		api.Fail(w, http.StatusNotFound, api.CodeScriptNotFound, "App not found")
		return
	}
	api.OK(w, http.StatusOK, h.appView(r, *app))
}

// deploy accepts a gzipped tarball of a Wrangler project and deploys it.
//
//	tar -czf - -C my-worker . | curl -X POST --data-binary @- \
//	  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/gzip" \
//	  https://api.<domain>/homeflare/v1/apps/my-worker/deployments?env=staging
func (h *handlers) deploy(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app := r.PathValue("app")
	if !wrangler.ValidName(app) || reserved[app] {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, fmt.Sprintf("invalid or reserved app name %q", app))
		return
	}
	dir, err := os.MkdirTemp("", "homeflare-upload-*")
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	defer os.RemoveAll(dir)
	if err := extractTarGz(http.MaxBytesReader(w, r.Body, MaxUpload), dir); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "upload: "+err.Error())
		return
	}

	id := auth.NewID()
	env := r.URL.Query().Get("env")
	res, err := h.d.Runtime.Deploy(r.Context(), runtime.DeployRequest{
		App: app, ProjectDir: dir, Env: env, VersionID: id, Secrets: map[string]string{},
	})
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, err.Error())
		return
	}

	now := h.d.Now()
	dep := store.Deployment{ID: id, RuntimeVersion: res.RuntimeVersion, CreatedOn: now, Env: env, Source: "api", Warnings: res.Warnings}
	var saved store.App
	err = h.d.Store.Update(func(st *store.State) error {
		for i := range st.Apps {
			if st.Apps[i].Name == app {
				st.Apps[i].ModifiedOn = now
				st.Apps[i].Deployments = append(st.Apps[i].Deployments, dep)
				saved = st.Apps[i]
				return nil
			}
		}
		saved = store.App{Name: app, CreatedOn: now, ModifiedOn: now, Deployments: []store.Deployment{dep}}
		st.Apps = append(st.Apps, saved)
		return nil
	})
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, "record deployment: "+err.Error())
		return
	}

	var msgs []api.Message
	if err := h.d.Runtime.Ensure(r.Context(), app); err != nil {
		h.d.Log.Error("start runtime", "app", app, "err", err)
		msgs = append(msgs, api.Message{Code: 10100, Message: "deployed, but starting the runtime failed: " + err.Error()})
	}
	for _, warn := range res.Warnings {
		msgs = append(msgs, api.Message{Code: 10101, Message: warn})
	}
	api.OK(w, http.StatusOK, map[string]any{
		"deployment": dep,
		"app":        h.appView(r, saved),
		"routes":     res.Routes,
	}, msgs...)
}

// extractTarGz unpacks regular files and directories into dir, rejecting
// absolute paths, ".." escapes and links.
func extractTarGz(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(hdr.Name)
		if name == "." {
			continue
		}
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe path %q", hdr.Name)
		}
		target := filepath.Join(dir, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			// symlinks, devices etc. are skipped
		}
	}
}
