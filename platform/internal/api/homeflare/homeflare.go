// Package homeflare serves Homeflare's own routes under /homeflare/v1: setup,
// Dashboard login, apps, deployments and rollback. They use the same tokens,
// sessions and envelope as the Cloudflare-compatible API.
package homeflare

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/version"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

const prefix = "/homeflare/v1"

func Register(mux *http.ServeMux, d *api.Deps) {
	h := &handlers{d}
	mux.HandleFunc("GET "+prefix+"/status", h.status)
	mux.HandleFunc("POST "+prefix+"/setup", h.setup)
	mux.HandleFunc("POST "+prefix+"/login", h.login)
	mux.HandleFunc("POST "+prefix+"/logout", h.logout)
	mux.HandleFunc("GET "+prefix+"/session", d.Require(auth.UserRead, h.session))
	mux.HandleFunc("GET "+prefix+"/apps", d.RequireAny(auth.WorkersScriptsRead, h.listApps))
	mux.HandleFunc("GET "+prefix+"/apps/{app}", d.Require(auth.WorkersScriptsRead, h.getApp))
	mux.HandleFunc("POST "+prefix+"/apps/{app}/deployments", d.Require(auth.WorkersScriptsEdit, h.upload))
	mux.HandleFunc("POST "+prefix+"/apps/{app}/deployments/{id}/rollback", d.Require(auth.WorkersScriptsEdit, h.rollback))
	mux.HandleFunc("POST "+prefix+"/apps/{app}/{action}", d.Require(auth.WorkersScriptsEdit, h.lifecycle))
	mux.HandleFunc("DELETE "+prefix+"/apps/{app}", d.Require(auth.WorkersScriptsEdit, h.deleteApp))
	registerDomains(mux, d, h)
	registerVars(mux, d, h)
	registerLogs(mux, d, h)
	registerViews(mux, d)
	registerUsage(mux, d, h)
	registerPools(mux, d, h)
	registerDoor(mux, d, h)
	registerIssues(mux, d, h)
	registerRuntime(mux, d, h)
	registerQueues(mux, d, h)
	registerMedia(mux, d, h)
	registerAI(mux, d, h)
	registerBrowser(mux, d, h)
	registerMCP(mux, d, h)
	registerStorage(mux, d, h)
	registerSource(mux, d, h)
	registerBuilds(mux, d, h)
	registerS3(mux, d, h)
	registerRouting(mux, d, h)
	registerOverview(mux, d, h)
	registerProcesses(mux, d, h)
	registerProcessActions(mux, d, h)
	registerContainers(mux, d, h)
	registerDNS(mux, d, h)
	registerAbout(mux, d, h)
	mux.HandleFunc(prefix+"/", func(w http.ResponseWriter, r *http.Request) {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "No route for that URI")
	})
}

type handlers struct{ d *api.Deps }

// status is unauthenticated: the Dashboard uses it to choose setup or login.
func (h *handlers) status(w http.ResponseWriter, r *http.Request) {
	setUp := false
	h.d.Store.View(func(st store.State) { setUp = len(st.Users) > 0 })
	edgeInfo := map[string]bool{"domains": h.d.Edge != nil, "dns": false, "tunnel": false}
	if h.d.Edge != nil {
		edgeInfo["dns"] = h.d.Edge.DNS != nil
		edgeInfo["tunnel"] = h.d.Edge.Ingress != nil
	}
	api.OK(w, http.StatusOK, map[string]any{"set_up": setUp, "domain": h.d.Config.Domain, "edge": edgeInfo, "version": version.Version})
}

type setupRequest struct {
	SetupToken string `json:"setup_token"`
	Username   string `json:"username"`
	Email      string `json:"email"`
	Password   string `json:"password"`
}

// setup creates the first user and an admin API token, using the one-time
// setup token printed in the platform's log. It also signs the user in.
func (h *handlers) setup(w http.ResponseWriter, r *http.Request) {
	var req setupRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if req.Username == "" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "username is required")
		return
	}
	if len(req.Password) < auth.MinPasswordLen {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "password must be at least 10 characters")
		return
	}
	pwHash, err := auth.HashPassword(req.Password)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	secret := auth.NewSecret()
	sessionSecret := auth.NewSecret()
	now := h.d.Now()
	var user store.User
	var tok store.Token
	err = h.d.Store.Update(func(st *store.State) error {
		if len(st.Users) > 0 || st.SetupHash == "" {
			return errAlreadySetUp
		}
		if auth.Hash(req.SetupToken) != st.SetupHash {
			return errBadSetupToken
		}
		user = store.User{ID: auth.NewID(), Username: req.Username, Email: req.Email, PasswordHash: pwHash, CreatedOn: now}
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
		st.Sessions = append(st.Sessions, store.Session{Hash: auth.Hash(sessionSecret), UserID: user.ID, CreatedOn: now, ExpiresOn: now.Add(auth.SessionTTL)})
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
	setSessionCookie(w, r, sessionSecret, now.Add(auth.SessionTTL))
	api.OK(w, http.StatusOK, map[string]any{
		"user":  userView(user),
		"token": map[string]any{"id": tok.ID, "name": tok.Name, "value": secret},
	})
}

var (
	errAlreadySetUp  = errors.New("already set up")
	errBadSetupToken = errors.New("bad setup token")
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *handlers) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	var user *store.User
	h.d.Store.View(func(st store.State) {
		for _, u := range st.Users {
			if u.Username == req.Username {
				user = &u
			}
		}
	})
	if user == nil || user.PasswordHash == "" || !auth.CheckPassword(user.PasswordHash, req.Password) {
		time.Sleep(500 * time.Millisecond) // slow down guessing
		api.Fail(w, http.StatusUnauthorized, api.CodeAuthError, "Incorrect username or password")
		return
	}
	secret := auth.NewSecret()
	now := h.d.Now()
	err := h.d.Store.Update(func(st *store.State) error {
		kept := st.Sessions[:0]
		for _, s := range st.Sessions {
			if now.Before(s.ExpiresOn) {
				kept = append(kept, s)
			}
		}
		st.Sessions = append(kept, store.Session{Hash: auth.Hash(secret), UserID: user.ID, CreatedOn: now, ExpiresOn: now.Add(auth.SessionTTL)})
		return nil
	})
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	setSessionCookie(w, r, secret, now.Add(auth.SessionTTL))
	api.OK(w, http.StatusOK, map[string]any{"user": userView(*user)})
}

func (h *handlers) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(api.SessionCookie); err == nil {
		hash := auth.Hash(c.Value)
		_ = h.d.Store.Update(func(st *store.State) error {
			kept := st.Sessions[:0]
			for _, s := range st.Sessions {
				if s.Hash != hash {
					kept = append(kept, s)
				}
			}
			st.Sessions = kept
			return nil
		})
	}
	setSessionCookie(w, r, "", time.Unix(0, 0))
	api.OK(w, http.StatusOK, nil)
}

func (h *handlers) session(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	// account_id is Homeflare's original account: the dashboard's view of
	// every Worker and pool.
	var account string
	h.d.Store.View(func(st store.State) { account = st.Account.ID })
	api.OK(w, http.StatusOK, map[string]any{"user": userView(p.User), "via": map[bool]string{true: "session", false: "token"}[p.FromSession()], "account_id": account,
		// How far back logs, metrics and resource samples go.
		"retention_days": int(h.d.Config.LogRetention.Hours() / 24)})
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, value string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     api.SessionCookie,
		Value:    value,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
		SameSite: http.SameSiteStrictMode,
	})
}

func userView(u store.User) map[string]any {
	return map[string]any{"id": u.ID, "username": u.Username, "email": u.Email, "created_on": u.CreatedOn}
}

// appView is an app as the API shows it: secret names only, never values.
type appView struct {
	Name       string    `json:"name"`
	CreatedOn  time.Time `json:"created_on"`
	ModifiedOn time.Time `json:"modified_on"`
	URL        string    `json:"url"`
	// DefaultDomain is whether URL (<app>.<domain>) serves the Worker;
	// Wrangler's workers_dev: false turns it off.
	DefaultDomain bool               `json:"default_domain"`
	Current       *store.Deployment  `json:"current,omitempty"`
	Deployments   []store.Deployment `json:"deployments"`
	Secrets       []string           `json:"secrets"`
	Vars          []deploy.VarInfo   `json:"vars"`
	Domains       []store.Hostname   `json:"domains"`
	Runtime       *runtime.AppStatus `json:"runtime,omitempty"`
	Bindings      []bindingView      `json:"bindings"`
	// Crons are the cron triggers Wrangler set (its schedules call).
	Crons []string `json:"crons"`
	// Consumes are the queues whose messages this Worker consumes.
	Consumes []string `json:"consumes"`
	// DeadLetters are the dead-letter queues its consumers send failed
	// messages to.
	DeadLetters []string `json:"dead_letters"`
	Git         *appGit  `json:"git,omitempty"`
	Stopped     bool     `json:"stopped"`
	Archived    bool     `json:"archived"`
	// RuntimeName is what runs it: celld, workerd or pool.
	RuntimeName string `json:"runtime_name"`
	// Pool is the workerd pool it runs in (runtime pool).
	Pool string `json:"pool,omitempty"`
}

// appGit is the connected repository, in brief.
type appGit struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
}

// bindingView is one of the Worker's bindings, as the Overview lists them.
type bindingView struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Target string `json:"target,omitempty"` // the database, bucket, namespace or class it points at
	ID     string `json:"id,omitempty"`     // the target's id, where its page needs one (D1, KV, Durable Object)
}

func bindingViews(st store.State, a store.App) []bindingView {
	out := []bindingView{}
	for _, b := range a.Bindings {
		str := func(k string) string { s, _ := b[k].(string); return s }
		v := bindingView{Name: str("name"), Type: str("type")}
		switch v.Type {
		case "plain_text", "json", "secret_text", "inherit":
			continue // shown under Variables and Secrets
		case "d1":
			v.Target = str("id")
			v.ID = v.Target
			if db := st.FindD1(v.Target); db != nil {
				v.Target = db.Name
			}
		case "r2_bucket":
			v.Target = str("bucket_name")
		case "kv_namespace":
			v.Target = str("namespace_id")
			v.ID = v.Target
			if ns := st.FindKV(v.Target); ns != nil {
				v.Target = ns.Title
			}
		case "durable_object_namespace":
			v.Target = str("class_name")
			owner := str("script_name")
			if owner == "" {
				owner = a.Name
			}
			v.ID = store.DONamespaceID(owner, v.Target)
		case "queue":
			v.Target = str("queue_name")
		case "workflow":
			v.Target = str("workflow_name")
		case "media":
			v.Target = "homeflare-media"
		case "ai":
			v.Target = "AI gateway"
		case "browser":
			v.Target = "homeflare-browser"
		case "images":
			v.Target = "homeflare-media"
		case "secrets_store_secret":
			v.Target = str("secret_name")
			v.ID = str("store_id")
			for _, ss := range st.SecretStores {
				if ss.ID == v.ID {
					v.Target = ss.Name + " / " + v.Target
				}
			}
		case "worker_loader":
			v.Target = "dynamic Workers"
		case "service":
			v.Target = str("service")
		case "ratelimit":
			// {"simple": {"limit": 100, "period": 60}}: N requests a period.
			if s, ok := b["simple"].(map[string]any); ok {
				limit, _ := s["limit"].(float64)
				period, _ := s["period"].(float64)
				v.Target = fmt.Sprintf("%g per %gs", limit, period)
			}
		case "send_email":
			switch {
			case str("destination_address") != "":
				v.Target = str("destination_address")
			case b["allowed_destination_addresses"] != nil:
				v.Target = "allowed addresses"
			default:
				v.Target = "verified addresses"
			}
		case "version_metadata":
			if cur, ok := a.Current(); ok {
				v.Target = cur.ID
				if cur.Tag != "" {
					v.Target += " (" + cur.Tag + ")"
				}
			}
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type+out[i].Name < out[j].Type+out[j].Name })
	return out
}

func (h *handlers) appView(r *http.Request, a store.App) appView {
	v := appView{
		Name: a.Name, CreatedOn: a.CreatedOn, ModifiedOn: a.ModifiedOn,
		URL: "https://" + a.Name + "." + h.d.Config.Domain, DefaultDomain: !a.NoDefaultDomain,
		Deployments: a.Deployments, Secrets: []string{}, Domains: h.domains(a.Name),
		Vars: deploy.ListVars(a), RuntimeName: a.RuntimeName(), Pool: poolOf(a),
	}
	v.Crons, v.Consumes, v.DeadLetters = []string{}, []string{}, []string{}
	if a.Crons != nil {
		v.Crons = append(v.Crons, *a.Crons...)
	}
	h.d.Store.View(func(st store.State) {
		v.Bindings = bindingViews(st, a)
		for _, q := range st.Queues {
			if q.Consumer != nil && q.Consumer.Script == a.Name {
				v.Consumes = append(v.Consumes, q.Name)
				if d := q.Consumer.DeadLetterQueue; d != "" && !slices.Contains(v.DeadLetters, d) {
					v.DeadLetters = append(v.DeadLetters, d)
				}
			}
		}
	})
	if v.Deployments == nil {
		v.Deployments = []store.Deployment{}
	}
	if cur, ok := a.Current(); ok {
		v.Current = &cur
	}
	if a.Git != nil {
		v.Git = &appGit{Repo: a.Git.Repo, Branch: a.Git.Branch}
	}
	v.Stopped, v.Archived = a.Stopped, a.Archived
	for name := range a.Secrets {
		v.Secrets = append(v.Secrets, name)
	}
	sort.Strings(v.Secrets)
	if st, err := h.d.Runtime.Status(r.Context(), a.Name); err == nil {
		v.Runtime = &st
	}
	return v
}

func (h *handlers) listApps(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var apps []store.App
	h.d.Store.View(func(st store.State) {
		// A token limited to some pools and Workers lists only those.
		sc := p.ScopeOf(auth.WorkersScriptsRead, st.Account.ID)
		for _, a := range st.Apps {
			if sc.Covers(auth.Target{Account: api.AppAccount(&st, a.Name), Worker: a.Name}) {
				apps = append(apps, a)
			}
		}
	})
	out := make([]appView, 0, len(apps))
	for _, a := range apps {
		out = append(out, h.appView(r, a))
	}
	api.List(w, out)
}

func (h *handlers) getApp(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var app *store.App
	h.d.Store.View(func(st store.State) {
		if a := st.FindApp(r.PathValue("app")); a != nil {
			app = a
		}
	})
	if app == nil {
		api.Fail(w, http.StatusNotFound, api.CodeScriptNotFound, "App not found")
		return
	}
	api.OK(w, http.StatusOK, h.appView(r, *app))
}

// upload accepts a gzipped tarball of a Wrangler project and deploys it.
//
//	tar -czf - -C my-worker . | curl -X POST --data-binary @- \
//	  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/gzip" \
//	  https://api.<domain>/homeflare/v1/apps/my-worker/deployments?env=staging
//
// A git build's token deploys only its own Worker (homeflare-deploy, for
// projects with containers), and the deployment records the commit.
func (h *handlers) upload(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	app := r.PathValue("app")
	gitRef, err := h.d.Builds.Claim(p.Token.ID, app)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	res, err := h.d.Deploy.Upload(r.Context(), app, r.URL.Query().Get("env"),
		http.MaxBytesReader(w, r.Body, deploy.MaxUpload))
	if err == nil && gitRef != nil {
		_ = h.d.Store.Update(func(st *store.State) error {
			if a := st.FindApp(app); a != nil && len(a.Deployments) > 0 {
				a.Deployments[len(a.Deployments)-1].Git = gitRef
				a.Deployments[len(a.Deployments)-1].Source = "git"
				res.App = *a
			}
			return nil
		})
		h.d.Builds.Deployed(gitRef.Build, res.Deployment.ID)
		res.Deployment.Git, res.Deployment.Source = gitRef, "git"
	}
	h.respondDeploy(w, r, res, err)
}

func (h *handlers) rollback(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	res, err := h.d.Deploy.Redeploy(r.Context(), r.PathValue("app"), r.PathValue("id"), "rollback")
	h.respondDeploy(w, r, res, err)
}

func (h *handlers) respondDeploy(w http.ResponseWriter, r *http.Request, res deploy.Result, err error) {
	var uerr deploy.UserError
	switch {
	case errors.Is(err, deploy.ErrNotFound):
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	case errors.As(err, &uerr):
		api.Fail(w, http.StatusBadRequest, api.CodeUnsupported, err.Error())
		return
	case err != nil:
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, h.deployView(r, res), deployMessages(res)...)
}

// deployView is the response body for a deployment.
func (h *handlers) deployView(r *http.Request, res deploy.Result) map[string]any {
	routes := res.Routes
	if routes == nil {
		routes = []wrangler.Route{}
	}
	return map[string]any{"deployment": res.Deployment, "app": h.appView(r, res.App), "routes": routes}
}

// deployMessages turns warnings and runtime start failures into envelope messages.
func deployMessages(res deploy.Result) []api.Message {
	var msgs []api.Message
	if res.StartErr != nil {
		msgs = append(msgs, api.Message{Code: 10100, Message: "deployed, but starting the runtime failed: " + res.StartErr.Error()})
	}
	for _, warn := range res.Warnings {
		msgs = append(msgs, api.Message{Code: 10101, Message: warn})
	}
	return msgs
}

func poolOf(a store.App) string {
	if a.Runtime == store.PoolRuntime {
		return a.Pool
	}
	return ""
}
