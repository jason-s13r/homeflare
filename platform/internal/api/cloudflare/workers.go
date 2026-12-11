package cloudflare

// Workers script uploads and the calls around them: what `wrangler deploy`
// needs. A script upload (bundle + metadata + assets) becomes a Wrangler
// project that is stored as a build and deployed like any other upload.

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/workers"
)

func registerWorkers(mux *http.ServeMux, d *api.Deps, h *handlers) {
	acct := prefix + "/accounts/{account_id}"
	script := acct + "/workers/scripts/{script_name}"
	read := func(f api.Handler) http.HandlerFunc { return d.Require(auth.WorkersScriptsRead, f) }
	edit := func(f api.Handler) http.HandlerFunc { return d.Require(auth.WorkersScriptsEdit, f) }

	mux.HandleFunc("GET "+acct+"/workers/services/{script_name}", read(h.getService))
	// wrangler delete: the Worker goes, its data stays (as the Dashboard's
	// delete does unless asked).
	mux.HandleFunc("DELETE "+acct+"/workers/services/{script_name}", edit(h.deleteScript))
	mux.HandleFunc("DELETE "+script, edit(h.deleteScript))
	mux.HandleFunc("PUT "+script, edit(h.putScript))
	mux.HandleFunc("POST "+script+"/versions", edit(h.putScript))
	mux.HandleFunc("GET "+script+"/versions", read(h.listVersions))
	mux.HandleFunc("GET "+script+"/versions/{version_id}", read(h.getVersion))
	mux.HandleFunc("GET "+script+"/deployments", read(h.listDeployments))
	mux.HandleFunc("POST "+script+"/deployments", edit(h.createDeployment))
	mux.HandleFunc("GET "+script+"/settings", read(h.scriptSettings))
	mux.HandleFunc("PATCH "+script+"/settings", edit(h.scriptSettings))
	mux.HandleFunc("GET "+script+"/script-settings", read(h.scriptSettings))
	mux.HandleFunc("PATCH "+script+"/script-settings", edit(h.scriptSettings))
	mux.HandleFunc("GET "+script+"/subdomain", read(h.scriptSubdomain))
	mux.HandleFunc("POST "+script+"/subdomain", edit(h.scriptSubdomain))
	mux.HandleFunc("GET "+script+"/schedules", read(h.getSchedules))
	mux.HandleFunc("PUT "+script+"/schedules", edit(h.putSchedules))
	mux.HandleFunc("POST "+script+"/assets-upload-session", edit(h.assetsSession))
	mux.HandleFunc("GET "+acct+"/workers/subdomain", read(h.accountSubdomain))
	mux.HandleFunc("GET "+acct+"/workers/workers/{script_name}", read(h.getWorker))
	// Authenticated by the upload session's JWT, not an API token.
	mux.HandleFunc("POST "+acct+"/workers/assets/upload", h.assetsUpload)
}

const maxScriptUpload = 128 << 20

func (h *handlers) appURL(app string) string {
	return fmt.Sprintf("https://%s.%s", app, h.d.Config.Domain)
}

// scriptTag is a stable id for an app, like Cloudflare's script tag.
func scriptTag(app string) string {
	sum := sha256.Sum256([]byte("homeflare-script:" + app))
	return hex.EncodeToString(sum[:16])
}

func (h *handlers) deployedApp(w http.ResponseWriter, r *http.Request) (store.App, store.Deployment, bool) {
	if !h.scriptAccountOK(w, r) {
		return store.App{}, store.Deployment{}, false
	}
	var app store.App
	var dep store.Deployment
	ok := false
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(r.PathValue("script_name")); a != nil {
			app = *a
			dep, ok = a.Current()
		}
	})
	if !ok {
		api.Fail(w, http.StatusNotFound, api.CodeScriptNotFound, "This Worker does not exist on your account.")
	}
	return app, dep, ok
}

func (h *handlers) scriptView(app store.App, dep store.Deployment) map[string]any {
	created := app.CreatedOn.UTC().Format(time.RFC3339Nano)
	modified := app.ModifiedOn.UTC().Format(time.RFC3339Nano)
	return map[string]any{
		"id": app.Name, "tag": scriptTag(app.Name), "etag": dep.ID,
		"handlers": []string{"fetch"}, "migration_tag": app.MigrationTag(),
		"created_on": created, "modified_on": modified,
		"last_deployed_from": "wrangler", "usage_model": "standard",
	}
}

func (h *handlers) getService(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, dep, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	api.OK(w, http.StatusOK, map[string]any{
		"id": app.Name, "created_on": app.CreatedOn, "modified_on": app.ModifiedOn,
		"default_environment": map[string]any{
			"environment": "production", "created_on": app.CreatedOn, "modified_on": app.ModifiedOn,
			"script": h.scriptView(app, dep),
		},
	})
}

func (h *handlers) deleteScript(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	res, err := h.d.Deploy.Delete(r.Context(), app.Name, false)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	msgs := []api.Message{}
	for _, m := range res.Warnings {
		msgs = append(msgs, api.Message{Code: 10100, Message: m})
	}
	api.OK(w, http.StatusOK, nil, msgs...)
}

func (h *handlers) putScript(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	scope, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	name := r.PathValue("script_name")
	if err := deploy.ValidApp(name); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	if h.d.Workers == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "script uploads aren't configured on this platform")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxScriptUpload)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "expected a multipart script upload: "+err.Error())
		return
	}
	defer r.MultipartForm.RemoveAll()
	metaJSON := r.FormValue("metadata")
	var modules []workers.Module
	for field, files := range r.MultipartForm.File {
		for _, fh := range files {
			b, err := readPart(fh)
			if err != nil {
				api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
				return
			}
			if field == "metadata" {
				metaJSON = string(b)
				continue
			}
			modules = append(modules, workers.Module{Name: field, Content: b, Type: fh.Header.Get("Content-Type")})
		}
	}
	var meta workers.Metadata
	if err := json.Unmarshal([]byte(metaJSON), &meta); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "invalid metadata: "+err.Error())
		return
	}

	var prev store.App
	var st store.State
	isNew := true
	h.d.Store.View(func(s store.State) {
		st = s
		if a := s.FindApp(name); a != nil {
			prev, isNew = *a, false
		}
	})
	// A new Worker runs in the account's pool, or, under Homeflare's own
	// account, on HOMEFLARE_NEW_APP_RUNTIME (pool "default" unless set).
	// An existing one stays where it is: move it with the runtime switch.
	if fleet := scopeApp(scope); fleet != "" && fleet != name {
		api.Fail(w, http.StatusConflict, api.CodeConflict, fmt.Sprintf("this account is the Worker %q's own: deploy %q with its own account, or into a pool", fleet, name))
		return
	}
	if isNew {
		prev.Runtime, prev.Pool = newAppRuntime(h.d.Config.NewAppRuntime, scope)
		if prev.Runtime == store.PoolRuntime {
			if err := h.d.Deploy.EnsurePoolRecord(prev.Pool); err != nil {
				api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
				return
			}
		}
	} else if scopePool(scope) != "" && (prev.Runtime != store.PoolRuntime || prev.Pool != scope) {
		api.Fail(w, http.StatusConflict, api.CodeConflict, fmt.Sprintf("the Worker %q exists outside the pool %q: move it with the runtime switch (pool:%s)", name, scope, scope))
		return
	}
	prep, err := h.d.Workers.Prepare(name, prev, st, meta, modules)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, workers.ErrBadToken) {
			status = http.StatusUnauthorized
		}
		api.Fail(w, status, api.CodeInvalidRequest, err.Error())
		return
	}
	defer os.RemoveAll(prep.Dir)

	{
		sealed := workers.SealSecrets(h.d.Deploy.Cipher, name, prep.Secrets, h.d.Now())
		err := h.d.Store.Update(func(s *store.State) error {
			a := s.FindApp(name)
			if a == nil {
				s.Apps = append(s.Apps, store.App{Name: name, Runtime: prev.Runtime, Pool: prev.Pool, CreatedOn: h.d.Now(), ModifiedOn: h.d.Now()})
				a = &s.Apps[len(s.Apps)-1]
			}
			if a.Secrets == nil {
				a.Secrets = map[string]store.Secret{}
			}
			for k, v := range sealed {
				a.Secrets[k] = v
			}
			a.Vars = prep.Vars
			return nil
		})
		if err != nil {
			api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
			return
		}
	}

	// A git build's token deploys its own Worker, and the deployment
	// records the commit.
	source, after := "wrangler", prep.Apply
	gitRef, err := h.d.Builds.Claim(p.Token.ID, name)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	if gitRef != nil {
		source = "git"
		after = func(st *store.State, a *store.App) {
			prep.Apply(st, a)
			a.Deployments[len(a.Deployments)-1].Git = gitRef
		}
	}
	tag, _ := meta.Annotations["workers/tag"].(string)
	message, _ := meta.Annotations["workers/message"].(string)
	ctx := deploy.WithVersionAnnotations(r.Context(), deploy.VersionAnnotations{Tag: tag, Message: message})
	res, err := h.d.Deploy.UploadDir(ctx, name, prep.Dir, source, after)
	if err == nil && gitRef != nil {
		h.d.Builds.Deployed(gitRef.Build, res.Deployment.ID)
		res.Deployment.Git = gitRef
	}
	if err != nil {
		var ue deploy.UserError
		if errors.As(err, &ue) {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
			return
		}
		h.d.Log.Error("script upload", "app", name, "err", err)
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, "deploy failed: "+err.Error())
		return
	}
	res.Warnings = append(res.Warnings, h.adoptHeldD1(ctx, name)...)
	var msgs []api.Message
	if res.StartErr != nil {
		msgs = append(msgs, api.Message{Code: 10100, Message: "deployed, but starting the runtime failed: " + res.StartErr.Error()})
	}
	for _, warn := range res.Warnings {
		msgs = append(msgs, api.Message{Code: 10101, Message: warn})
	}
	view := h.scriptView(res.App, res.Deployment)
	view["deployment_id"] = res.Deployment.ID
	view["startup_time_ms"] = 0
	// For POST .../versions.
	view["id"] = res.Deployment.ID
	if r.Method == http.MethodPut {
		view["id"] = name
	}
	view["number"] = len(res.App.Deployments)
	view["resources"] = map[string]any{"script": map[string]any{"etag": res.Deployment.ID}, "bindings": bindingsView(res.App)}
	api.OK(w, http.StatusOK, view, msgs...)
}

func readPart(fh *multipart.FileHeader) ([]byte, error) {
	f, err := fh.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// Versions are Homeflare's deployments: every one keeps its build, so any of
// them can be deployed again (wrangler rollback / versions deploy).
//
// Bindings are recorded per Worker, not per version, so only the newest
// version lists them (Wrangler reads them right after an upload to find each
// container's Durable Object namespace).
func versionView(app store.App, i int) map[string]any {
	dep, number := app.Deployments[i], i+1
	bindings := []map[string]any{}
	if number == len(app.Deployments) {
		bindings = bindingsView(app)
	}
	created := dep.CreatedOn.UTC().Format(time.RFC3339Nano)
	return map[string]any{
		"id": dep.ID, "number": number,
		"metadata": map[string]any{
			"created_on": created, "modified_on": created, "source": "wrangler", "author_email": "",
			"has_preview": false,
		},
		"annotations": annotations(dep),
		"resources": map[string]any{
			"script":         map[string]any{"etag": dep.ID, "handlers": []string{"fetch"}},
			"script_runtime": map[string]any{},
			"bindings":       bindings,
		},
	}
}

// bindingsView is the app's bindings as Cloudflare lists them: a Durable
// Object binding to a class of this Worker carries its namespace_id.
func bindingsView(app store.App) []map[string]any {
	out := make([]map[string]any, 0, len(app.Bindings))
	for _, b := range app.Bindings {
		v := make(map[string]any, len(b)+1)
		for k, x := range b {
			v[k] = x
		}
		if v["type"] == "durable_object_namespace" {
			class, _ := v["class_name"].(string)
			script, _ := v["script_name"].(string)
			if class != "" && (script == "" || script == app.Name) {
				v["namespace_id"] = namespaceID(app.Name, class)
			}
		}
		out = append(out, v)
	}
	return out
}

func (h *handlers) listVersions(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	items := []map[string]any{}
	for i := len(app.Deployments) - 1; i >= 0; i-- { // newest first
		items = append(items, versionView(app, i))
	}
	api.OK(w, http.StatusOK, map[string]any{"items": items})
}

func (h *handlers) getVersion(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	want := strings.ReplaceAll(r.PathValue("version_id"), "-", "")
	for i, d := range app.Deployments {
		if d.ID == want {
			api.OK(w, http.StatusOK, versionView(app, i))
			return
		}
	}
	api.Fail(w, http.StatusNotFound, api.CodeNotFound, "Version not found")
}

// trigger maps a deployment's source to Cloudflare's workers/triggered_by.
func trigger(source string) string {
	switch source {
	case "secrets":
		return "secret"
	case "rollback":
		return "rollback"
	default:
		return "upload"
	}
}

func (h *handlers) deploymentView(app store.App, dep store.Deployment) map[string]any {
	return map[string]any{
		"id": dep.ID, "source": "wrangler", "strategy": "percentage",
		"created_on":  dep.CreatedOn.UTC().Format(time.RFC3339Nano),
		"versions":    []map[string]any{{"version_id": dep.ID, "percentage": 100}},
		"annotations": annotations(dep),
	}
}

// annotations are a version's or deployment's Cloudflare annotations.
func annotations(dep store.Deployment) map[string]any {
	a := map[string]any{"workers/triggered_by": trigger(dep.Source)}
	if dep.Tag != "" {
		a["workers/tag"] = dep.Tag
	}
	if dep.Message != "" {
		a["workers/message"] = dep.Message
	}
	return a
}

// listDeployments lists every deployment, newest first (Wrangler's rollback
// picks the one before the current).
func (h *handlers) listDeployments(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	out := []any{}
	for i := len(app.Deployments) - 1; i >= 0; i-- {
		out = append(out, h.deploymentView(app, app.Deployments[i]))
	}
	api.OK(w, http.StatusOK, map[string]any{"deployments": out})
}

// createDeployment makes one version current (Homeflare deploys a version as
// it's uploaded, so this is a no-op for the current one and a rollback for
// an older one). Traffic splits aren't supported.
func (h *handlers) createDeployment(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, dep, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	var req struct {
		Versions []struct {
			VersionID  string  `json:"version_id"`
			Percentage float64 `json:"percentage"`
		} `json:"versions"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Versions) != 1 || req.Versions[0].Percentage != 100 {
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, "Homeflare deploys one version at 100%; gradual deployments aren't supported")
		return
	}
	want := strings.ReplaceAll(req.Versions[0].VersionID, "-", "")
	if want != dep.ID {
		res, err := h.d.Deploy.Redeploy(r.Context(), app.Name, want, "rollback")
		if err != nil {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
			return
		}
		app, dep = res.App, res.Deployment
	}
	api.OK(w, http.StatusOK, h.deploymentView(app, dep))
}

func (h *handlers) scriptSettings(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	bindings := append([]map[string]any{}, app.Bindings...)
	for _, v := range deploy.ListVars(app) {
		bd := map[string]any{"name": v.Name, "type": v.Type}
		if v.Type == "json" {
			bd["json"] = v.JSON
		} else {
			bd["text"] = v.Text
		}
		bindings = append(bindings, bd)
	}
	api.OK(w, http.StatusOK, map[string]any{
		"bindings": bindings, "logpush": false, "placement": map[string]any{},
		"tail_consumers": []any{}, "observability": map[string]any{"enabled": false},
		"usage_model": "standard", "tags": []string{},
	})
}

// scriptSubdomain is the app's default domain, <app>.<domain>, Homeflare's
// workers.dev. Wrangler POSTs {enabled} on every deploy from the config's
// workers_dev (false by default once a Worker has routes); off, the edge
// answers 404 there and custom domains keep serving. Returning its URL makes
// Wrangler print it instead of a workers.dev address.
func (h *handlers) scriptSubdomain(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	name := r.PathValue("script_name")
	if r.Method == http.MethodPost {
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if !api.DecodeJSON(w, r, &req) {
			return
		}
		if req.Enabled != nil {
			changed := false
			err := h.d.Store.Update(func(st *store.State) error {
				a := st.FindApp(name)
				if a == nil {
					return deploy.ErrNotFound
				}
				changed = a.NoDefaultDomain == *req.Enabled
				a.NoDefaultDomain = !*req.Enabled
				return nil
			})
			if errors.Is(err, deploy.ErrNotFound) {
				api.Fail(w, http.StatusNotFound, api.CodeScriptNotFound, "This Worker does not exist on your account.")
				return
			}
			if err != nil {
				api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
				return
			}
			if changed && h.d.Edge != nil {
				h.d.Edge.Apply(r.Context())
			}
		}
	}
	api.OK(w, http.StatusOK, h.subdomainView(name))
}

func (h *handlers) subdomainView(name string) map[string]any {
	enabled := true
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(name); a != nil {
			enabled = !a.NoDefaultDomain
		}
	})
	return map[string]any{"enabled": enabled, "previews_enabled": false, "url": h.appURL(name)}
}

// getWorker answers Cloudflare's newer Workers API, which Wrangler reads for
// the Worker's subdomain settings.
func (h *handlers) getWorker(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	api.OK(w, http.StatusOK, map[string]any{
		"id": scriptTag(app.Name), "name": app.Name, "created_on": app.CreatedOn, "updated_on": app.ModifiedOn,
		"subdomain":            h.subdomainView(app.Name),
		"previews_base_config": map[string]any{},
		"observability":        map[string]any{"enabled": false},
		"tags":                 []string{},
	})
}

func (h *handlers) accountSubdomain(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"subdomain": h.d.Config.Domain})
}

func (h *handlers) getSchedules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"schedules": schedulesView(cronList(app))})
}

func cronList(app store.App) []string {
	if app.Crons == nil {
		return nil
	}
	return *app.Crons
}

func schedulesView(crons []string) []map[string]any {
	out := []map[string]any{}
	for _, c := range crons {
		out = append(out, map[string]any{"cron": c})
	}
	return out
}

// putSchedules sets the app's cron triggers. celld reads them from the
// config, so a change redeploys the current build with the new crons.
func (h *handlers) putSchedules(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, _, ok := h.deployedApp(w, r)
	if !ok {
		return
	}
	var req []struct {
		Cron string `json:"cron"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	crons := []string{}
	for _, c := range req {
		crons = append(crons, c.Cron)
	}
	if app.Crons == nil || strings.Join(crons, "\n") != strings.Join(*app.Crons, "\n") {
		if err := h.d.Deploy.SetCrons(r.Context(), app.Name, crons); err != nil {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
			return
		}
	}
	api.OK(w, http.StatusOK, map[string]any{"schedules": schedulesView(crons)})
}

func (h *handlers) assetsSession(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	if h.d.Workers == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "asset uploads aren't configured on this platform")
		return
	}
	var req struct {
		Manifest map[string]workers.ManifestEntry `json:"manifest"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20))
	if err := dec.Decode(&req); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "invalid manifest: "+err.Error())
		return
	}
	jwt, buckets, err := h.d.Workers.Assets.Start(r.PathValue("script_name"), req.Manifest)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"jwt": jwt, "buckets": buckets})
}

// assetsUpload receives asset files for an upload session (base64 parts named
// by hash, authenticated with the session JWT).
func (h *handlers) assetsUpload(w http.ResponseWriter, r *http.Request) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	if h.d.Workers == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "asset uploads aren't configured on this platform")
		return
	}
	tok := api.BearerToken(r)
	r.Body = http.MaxBytesReader(w, r.Body, maxScriptUpload)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "expected multipart asset files: "+err.Error())
		return
	}
	defer r.MultipartForm.RemoveAll()
	b64 := r.URL.Query().Get("base64") == "true"
	files := map[string][]byte{}
	for field, fhs := range r.MultipartForm.File {
		for _, fh := range fhs {
			b, err := readPart(fh)
			if err != nil {
				api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
				return
			}
			if b64 {
				if b, err = base64.StdEncoding.DecodeString(string(b)); err != nil {
					api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "asset "+field+": invalid base64")
					return
				}
			}
			files[field] = b
		}
	}
	done, err := h.d.Workers.Assets.Upload(tok, files)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, workers.ErrBadToken) {
			status = http.StatusUnauthorized
		}
		api.Fail(w, status, api.CodeAuthError, err.Error())
		return
	}
	if done == "" {
		api.OK(w, http.StatusAccepted, map[string]any{})
		return
	}
	api.OK(w, http.StatusCreated, map[string]any{"jwt": done})
}

// newAppRuntime is where a new Worker runs: in the request's pool, or by
// the platform's setting ("celld", "workerd", "pool" or "pool:<name>").
func newAppRuntime(setting, scope string) (runtime, pool string) {
	if scopeApp(scope) != "" {
		return "", "" // celld_<app>, its own celld pool
	}
	if scope != "" {
		return store.PoolRuntime, scope
	}
	switch {
	case setting == store.PoolRuntime:
		return store.PoolRuntime, deploy.DefaultPool
	case strings.HasPrefix(setting, store.PoolRuntime+":"):
		return store.PoolRuntime, strings.TrimPrefix(setting, store.PoolRuntime+":")
	case setting == "" || setting == "celld":
		return "", ""
	}
	return setting, ""
}
