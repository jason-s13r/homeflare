package homeflare

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/builds"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Git deploys: a Worker's repository settings, its builds and their logs,
// and the push webhook.

func registerBuilds(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/apps/{app}/git", d.Require(auth.BuildsEdit, h.getGit))
	mux.HandleFunc("PUT "+prefix+"/apps/{app}/git", d.Require(auth.BuildsEdit, h.putGit))
	mux.HandleFunc("DELETE "+prefix+"/apps/{app}/git", d.Require(auth.BuildsEdit, h.deleteGit))
	mux.HandleFunc("POST "+prefix+"/apps/{app}/git/webhook", h.webhook)
	mux.HandleFunc("POST "+prefix+"/apps/{app}/git/hook", d.Require(auth.BuildsEdit, h.setupHook))
	mux.HandleFunc("DELETE "+prefix+"/apps/{app}/git/hook", d.Require(auth.BuildsEdit, h.removeHook))
	mux.HandleFunc("GET "+prefix+"/git/accounts", d.Require(auth.BuildsRead, h.listAccounts))
	mux.HandleFunc("POST "+prefix+"/git/accounts", d.Require(auth.BuildsEdit, h.addAccount))
	mux.HandleFunc("DELETE "+prefix+"/git/accounts/{id}", d.Require(auth.BuildsEdit, h.removeAccount))
	mux.HandleFunc("GET "+prefix+"/git/accounts/{id}/repos", d.Require(auth.BuildsEdit, h.accountRepos))
	mux.HandleFunc("POST "+prefix+"/git/branches", d.Require(auth.BuildsEdit, h.branches))
	mux.HandleFunc("GET "+prefix+"/settings/webhooks", d.RequireAny(auth.BuildsRead, h.getWebhooks))
	mux.HandleFunc("PUT "+prefix+"/settings/webhooks", d.Require(auth.HomeflareAdmin, h.putWebhooks))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/builds", d.Require(auth.BuildsRead, h.listBuilds))
	mux.HandleFunc("POST "+prefix+"/apps/{app}/builds", d.Require(auth.BuildsEdit, h.startBuild))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/builds/{id}", d.Require(auth.BuildsRead, h.getBuild))
	mux.HandleFunc("POST "+prefix+"/apps/{app}/builds/{id}/cancel", d.Require(auth.BuildsEdit, h.cancelBuild))
	mux.HandleFunc("GET "+prefix+"/apps/{app}/builds/{id}/log", d.Require(auth.BuildsRead, h.buildLog))
}

func (h *handlers) builds(w http.ResponseWriter) *builds.Service {
	if h.d.Builds == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "git builds are turned off on this Homeflare")
	}
	return h.d.Builds
}

type gitView struct {
	Repo          string            `json:"repo"`
	Branch        string            `json:"branch"`
	RootDir       string            `json:"root_dir"`
	BuildCommand  string            `json:"build_command"`
	DeployCommand string            `json:"deploy_command"`
	DefaultDeploy string            `json:"default_deploy_command"`
	OutputDir     string            `json:"output_dir"`
	Vars          map[string]string `json:"vars"`
	Poll          bool              `json:"poll"`
	HasToken      bool              `json:"has_token"`
	AccountID     string            `json:"account_id,omitempty"`
	// HookCreated is set when Homeflare created the webhook on the git
	// host; HookStale when it sends somewhere other than WebhookURL now.
	HookCreated   bool      `json:"hook_created"`
	HookStale     bool      `json:"hook_stale"`
	WebhookURL    string    `json:"webhook_url"`
	WebhookSecret string    `json:"webhook_secret"`
	ModifiedOn    time.Time `json:"modified_on"`
}

func (h *handlers) gitView(r *http.Request, app string, g store.GitConfig) gitView {
	vars := g.Vars
	if vars == nil {
		vars = map[string]string{}
	}
	hookURL := h.webhookBase(r) + prefix + "/apps/" + app + "/git/webhook"
	return gitView{
		HookCreated: g.WebhookID != "", HookStale: g.WebhookID != "" && g.WebhookURL != hookURL,
		Repo: g.Repo, Branch: g.Branch, RootDir: g.RootDir, BuildCommand: g.BuildCommand,
		DeployCommand: g.DeployCommand, DefaultDeploy: builds.DefaultDeployCommand, OutputDir: g.OutputDir,
		Vars: vars, Poll: g.Poll, HasToken: g.Token != nil, AccountID: g.AccountID, ModifiedOn: g.ModifiedOn,
		WebhookURL:    hookURL,
		WebhookSecret: h.d.Builds.WebhookSecret(app, g),
	}
}

// webhookBase is where git hosts send webhooks: the public webhook
// hostname when it's on, otherwise the API's own origin.
func (h *handlers) webhookBase(r *http.Request) string {
	if h.d.Edge != nil {
		if w := h.d.Edge.Webhooks(); w.Enabled {
			return "https://" + w.Host.Name
		}
	}
	return h.apiBase(r)
}

type webhooksView struct {
	Enabled  bool   `json:"enabled"`
	Hostname string `json:"hostname"`
	Status   string `json:"status,omitempty"`
	Error    string `json:"error,omitempty"`
	Note     string `json:"note,omitempty"`
	Warning  string `json:"warning,omitempty"`
	// Tunnel is false when there's no Cloudflare Tunnel to publish through.
	Tunnel bool   `json:"tunnel"`
	APIURL string `json:"api_url"` // where webhooks go while this is off
	Path   string `json:"path"`
}

func (h *handlers) webhooksView(r *http.Request) webhooksView {
	v := webhooksView{APIURL: h.apiBase(r), Path: edge.WebhookPath}
	if h.d.Edge == nil {
		return v
	}
	w := h.d.Edge.Webhooks()
	v.Enabled, v.Hostname, v.Tunnel = w.Enabled, w.Host.Name, h.d.Edge.CanPublish()
	v.Status, v.Error, v.Note, v.Warning = w.Host.Status, w.Host.Error, w.Host.Note, w.Host.Warning
	return v
}

// hookView is one Worker's git connection, as the Webhooks page lists it.
type hookView struct {
	App    string `json:"app"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Poll   bool   `json:"poll"`
	// HookCreated: Homeflare created the webhook on the git host; HookStale:
	// it sends somewhere other than WebhookURL now.
	HookCreated bool   `json:"hook_created"`
	HookStale   bool   `json:"hook_stale"`
	WebhookURL  string `json:"webhook_url"`
}

func (h *handlers) getWebhooks(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	out := struct {
		webhooksView
		Hooks []hookView `json:"hooks"`
	}{webhooksView: h.webhooksView(r), Hooks: []hookView{}}
	base := h.webhookBase(r)
	h.d.Store.View(func(st store.State) {
		sc := p.ScopeOf(auth.BuildsRead, st.Account.ID)
		for _, a := range st.Apps {
			if a.Git == nil || !sc.Covers(auth.Target{Account: api.AppAccount(&st, a.Name), Worker: a.Name}) {
				continue
			}
			url := base + prefix + "/apps/" + a.Name + "/git/webhook"
			out.Hooks = append(out.Hooks, hookView{
				App: a.Name, Repo: a.Git.Repo, Branch: a.Git.Branch, Poll: a.Git.Poll,
				HookCreated: a.Git.WebhookID != "", HookStale: a.Git.WebhookID != "" && a.Git.WebhookURL != url, WebhookURL: url,
			})
		}
	})
	api.OK(w, http.StatusOK, out)
}

// putWebhooks: {"enabled": true, "hostname": "hooks.example.com"}.
func (h *handlers) putWebhooks(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Enabled  bool   `json:"enabled"`
		Hostname string `json:"hostname"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if h.d.Edge == nil {
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, "custom domains aren't set up on this Homeflare (HOMEFLARE_EDGE_DIR)")
		return
	}
	if _, err := h.d.Edge.SetWebhooks(r.Context(), req.Hostname, req.Enabled); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	h.getWebhooks(w, r, p)
}

// apiBase is the API's public origin: https://api.<domain>.
func (h *handlers) apiBase(r *http.Request) string {
	if h.d.Config.Domain != "" {
		return "https://api." + h.d.Config.Domain
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (h *handlers) getGit(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.builds(w) == nil {
		return
	}
	app := r.PathValue("app")
	var g *store.GitConfig
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			g = a.Git
		}
	})
	if g == nil {
		api.OK(w, http.StatusOK, nil)
		return
	}
	api.OK(w, http.StatusOK, h.gitView(r, app, *g))
}

// putGit connects or updates the repository. {"build": true} also queues a
// build of the branch's latest commit.
func (h *handlers) putGit(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	app := r.PathValue("app")
	if err := deploy.ValidApp(app); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	var req struct {
		builds.ConfigInput
		Build bool `json:"build"`
		// Runtime places a new Worker (see deploy.Place).
		Runtime string `json:"runtime"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	var msgs []api.Message
	var prev *store.GitConfig
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil && a.Git != nil {
			c := *a.Git
			prev = &c
		}
	})
	if prev != nil && prev.WebhookID != "" && (prev.Repo != strings.TrimSpace(req.Repo) || prev.AccountID != req.AccountID) {
		if err := svc.RemoveWebhook(r.Context(), app); err != nil {
			msgs = append(msgs, api.Message{Code: 10103, Message: "Couldn't remove the old repository's webhook: " + err.Error()})
		}
	}
	if err := h.d.Deploy.Place(app, req.Runtime); err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	g, err := svc.Connect(app, p.User.ID, req.ConfigInput)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	// Check the repository and branch are reachable before saying it worked.
	sha, herr := svc.Head(r.Context(), app)
	if herr != nil {
		msgs = append(msgs, api.Message{Code: 10102, Message: "Saved, but Homeflare couldn't read the branch: " + herr.Error()})
	}
	if req.Build {
		if _, err := svc.Trigger(app, "manual", sha, "", ""); err != nil {
			api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
			return
		}
	}
	api.OK(w, http.StatusOK, h.gitView(r, app, g), msgs...)
}

func (h *handlers) deleteGit(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	var msgs []api.Message
	if err := svc.RemoveWebhook(r.Context(), r.PathValue("app")); err != nil {
		msgs = append(msgs, api.Message{Code: 10103, Message: "Couldn't remove the webhook on the git host: " + err.Error()})
	}
	if err := svc.Disconnect(r.PathValue("app")); err != nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	}
	api.OK(w, http.StatusOK, nil, msgs...)
}

func (h *handlers) setupHook(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	app := r.PathValue("app")
	g, err := svc.SetupWebhook(r.Context(), app, h.webhookBase(r)+prefix+"/apps/"+app+"/git/webhook")
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, h.gitView(r, app, g))
}

func (h *handlers) removeHook(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	if err := svc.RemoveWebhook(r.Context(), r.PathValue("app")); err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, nil)
}

// webhook takes pushes from GitHub, Forgejo/Gitea or GitLab. It's
// authenticated by the payload's signature rather than a token.
func (h *handlers) webhook(w http.ResponseWriter, r *http.Request) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	note, err := svc.Webhook(r.PathValue("app"), r.Header, body)
	switch {
	case errors.Is(err, builds.ErrNotConnected):
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
	case errors.Is(err, builds.ErrBadSignature):
		api.Fail(w, http.StatusUnauthorized, api.CodeAuthError, err.Error())
	case err != nil:
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
	default:
		api.OK(w, http.StatusOK, map[string]string{"result": note})
	}
}

func (h *handlers) listBuilds(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if h.d.Builds == nil {
		api.OK(w, http.StatusOK, []store.Build{})
		return
	}
	list := h.d.Builds.List(r.PathValue("app"))
	if list == nil {
		list = []store.Build{}
	}
	api.OK(w, http.StatusOK, list)
}

func (h *handlers) startBuild(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	app := r.PathValue("app")
	sha, err := svc.Head(r.Context(), app)
	if errors.Is(err, builds.ErrNotConnected) {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	if err != nil {
		h.d.Log.Warn("look up branch", "app", app, "err", err) // the build fetches the branch itself
	}
	b, err := svc.Trigger(app, "manual", sha, "", "")
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, b)
}

func (h *handlers) getBuild(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	b, err := svc.Get(r.PathValue("app"), r.PathValue("id"))
	if err != nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	}
	api.OK(w, http.StatusOK, b)
}

func (h *handlers) cancelBuild(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	if err := svc.Cancel(r.PathValue("app"), r.PathValue("id")); err != nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	}
	api.OK(w, http.StatusOK, nil)
}

// buildLog returns the log as text, or with ?follow=1 streams it as
// server-sent events: "log" events carry new text, and a final "done" event
// carries the build as JSON.
func (h *handlers) buildLog(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	app, id := r.PathValue("app"), r.PathValue("id")
	if _, err := svc.Get(app, id); err != nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	}
	path := filepath.Join(svc.BuildDir(id), "log")
	if r.URL.Query().Get("follow") == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		f, err := os.Open(path)
		if err != nil {
			return // not started yet
		}
		defer f.Close()
		_, _ = io.Copy(w, f)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	var offset int64
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	send := func(event, data string) {
		fmt.Fprintf(w, "event: %s\n", event)
		// A bare \r would end an SSE line; progress bars use them.
		data = strings.ReplaceAll(strings.ReplaceAll(data, "\r\n", "\n"), "\r", "\n")
		for _, line := range strings.Split(data, "\n") {
			fmt.Fprintf(w, "data: %s\n", line)
		}
		fmt.Fprint(w, "\n")
	}
	for {
		b, _ := svc.Get(app, id)
		if f, err := os.Open(path); err == nil {
			if _, err := f.Seek(offset, io.SeekStart); err == nil {
				chunk, _ := io.ReadAll(io.LimitReader(f, 1<<20))
				if len(chunk) > 0 {
					offset += int64(len(chunk))
					send("log", string(chunk))
				}
			}
			f.Close()
		}
		if b.FinishedOn != nil {
			send("done", mustJSON(b))
			flusher.Flush()
			return
		}
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

type accountView struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"`
	BaseURL   string    `json:"base_url"`
	Login     string    `json:"login"`
	CreatedOn time.Time `json:"created_on"`
}

func (h *handlers) listAccounts(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	out := []accountView{}
	if h.d.Builds != nil {
		for _, a := range h.d.Builds.Accounts() {
			out = append(out, accountView{a.ID, a.Provider, a.BaseURL, a.Login, a.CreatedOn})
		}
	}
	api.OK(w, http.StatusOK, out)
}

func (h *handlers) addAccount(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	var in builds.AccountInput
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	a, err := svc.AddAccount(r.Context(), in)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, accountView{a.ID, a.Provider, a.BaseURL, a.Login, a.CreatedOn})
}

func (h *handlers) removeAccount(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	if err := svc.RemoveAccount(r.PathValue("id")); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, builds.ErrAccountNotFound) {
			status = http.StatusNotFound
		}
		api.Fail(w, status, api.CodeInvalidRequest, err.Error())
		return
	}
	api.OK(w, http.StatusOK, nil)
}

func (h *handlers) accountRepos(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	repos, err := svc.Repos(r.Context(), r.PathValue("id"))
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, builds.ErrAccountNotFound) {
			status = http.StatusNotFound
		}
		api.Fail(w, status, api.CodeInvalidRequest, err.Error())
		return
	}
	if repos == nil {
		repos = []builds.Repo{}
	}
	api.OK(w, http.StatusOK, repos)
}

// branches: {"repo": url, "account_id": ..., "token": ..., "app": ...}. With
// only "app", the Worker's saved token is used for its own repository.
func (h *handlers) branches(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	svc := h.builds(w)
	if svc == nil {
		return
	}
	var req struct {
		Repo      string `json:"repo"`
		AccountID string `json:"account_id"`
		Token     string `json:"token"`
		App       string `json:"app"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	token := req.Token
	if token == "" && req.AccountID == "" && req.App != "" {
		token = svc.SavedToken(req.App, req.Repo)
	}
	list, def, err := svc.RepoBranches(r.Context(), req.Repo, req.AccountID, token)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	if list == nil {
		list = []string{}
	}
	api.OK(w, http.StatusOK, map[string]any{"branches": list, "default": def})
}
