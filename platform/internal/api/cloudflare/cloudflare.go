// Package cloudflare serves the Cloudflare-compatible API under /client/v4.
// Shapes follow Cloudflare's API so Wrangler and other tools work unchanged.
package cloudflare

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const prefix = "/client/v4"

func Register(mux *http.ServeMux, d *api.Deps) {
	h := &handlers{d}
	registerWorkers(mux, d, h)
	registerStorage(mux, d, h)
	registerTails(mux, d, h)
	registerObjects(mux, d, h)
	registerRoutes(mux, d, h)
	registerKV(mux, d, h)
	registerQueues(mux, d, h)
	registerSecretsStore(mux, d, h)
	registerWorkflows(mux, d, h)
	registerContainers(mux, d, h)
	mux.HandleFunc("GET "+prefix+"/user/tokens/verify", h.verify)
	// Cloudflare verifies account-owned tokens here. Homeflare has one account
	// and its tokens work for it, so this answers the same as the user form.
	mux.HandleFunc("GET "+prefix+"/accounts/{account_id}/tokens/verify", func(w http.ResponseWriter, r *http.Request) {
		if h.scriptAccountOK(w, r) {
			h.verify(w, r)
		}
	})
	mux.HandleFunc("GET "+prefix+"/user", d.Require(auth.UserRead, h.user))
	mux.HandleFunc("GET "+prefix+"/user/tokens/permission_groups", d.Require(auth.TokensRead, h.permissionGroups))
	mux.HandleFunc("GET "+prefix+"/user/tokens", d.Require(auth.TokensRead, h.listTokens))
	mux.HandleFunc("POST "+prefix+"/user/tokens", d.Require(auth.TokensWrite, h.createToken))
	mux.HandleFunc("GET "+prefix+"/user/tokens/{id}", d.Require(auth.TokensRead, h.getToken))
	mux.HandleFunc("DELETE "+prefix+"/user/tokens/{id}", d.Require(auth.TokensWrite, h.deleteToken))
	mux.HandleFunc("GET "+prefix+"/accounts", d.RequireAny(auth.AccountRead, h.listAccounts))
	mux.HandleFunc("GET "+prefix+"/accounts/{account_id}", d.RequireAny(auth.AccountRead, h.getAccount))
	mux.HandleFunc("GET "+prefix+"/memberships", d.RequireAny(auth.AccountRead, h.memberships))
	mux.HandleFunc("GET "+prefix+"/accounts/{account_id}/workers/scripts", d.Require(auth.WorkersScriptsRead, h.listScripts))
	secrets := prefix + "/accounts/{account_id}/workers/scripts/{script_name}/secrets"
	mux.HandleFunc("GET "+secrets, d.Require(auth.WorkersScriptsRead, h.listSecrets))
	mux.HandleFunc("PUT "+secrets, d.Require(auth.WorkersScriptsEdit, h.putSecret))
	mux.HandleFunc("GET "+secrets+"/{secret_name}", d.Require(auth.WorkersScriptsRead, h.getSecret))
	mux.HandleFunc("DELETE "+secrets+"/{secret_name}", d.Require(auth.WorkersScriptsEdit, h.deleteSecret))
	domains := prefix + "/accounts/{account_id}/workers/domains"
	mux.HandleFunc("GET "+domains, d.Require(auth.WorkersScriptsRead, h.listDomains))
	mux.HandleFunc("PUT "+domains, d.Require(auth.WorkersScriptsEdit, h.attachDomain))
	mux.HandleFunc("GET "+domains+"/{domain_id}", d.Require(auth.WorkersScriptsRead, h.getDomain))
	mux.HandleFunc("DELETE "+domains+"/{domain_id}", d.Require(auth.WorkersScriptsEdit, h.detachDomain))
	mux.HandleFunc(prefix+"/", func(w http.ResponseWriter, r *http.Request) {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "No route for that URI")
	})
}

type handlers struct{ d *api.Deps }

// verify follows Cloudflare's /user/tokens/verify, including its 401 + code
// 1000 for invalid tokens.
func (h *handlers) verify(w http.ResponseWriter, r *http.Request) {
	var p auth.Principal
	var err error
	h.d.Store.View(func(st store.State) { p, err = auth.Verify(st, api.BearerToken(r), h.d.Now()) })
	if err != nil {
		api.Fail(w, http.StatusUnauthorized, api.CodeInvalidToken, "Invalid API Token")
		return
	}
	res := map[string]any{"id": p.Token.ID, "status": "active"}
	if p.Token.ExpiresOn != nil {
		res["expires_on"] = p.Token.ExpiresOn.UTC().Format(time.RFC3339)
	}
	api.OK(w, http.StatusOK, res, api.Message{Code: 10000, Message: "This API Token is valid and active"})
}

func (h *handlers) user(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	api.OK(w, http.StatusOK, map[string]any{
		"id":            p.User.ID,
		"email":         p.User.Email,
		"username":      p.User.Username,
		"first_name":    nil,
		"last_name":     nil,
		"suspended":     false,
		"has_pro_zones": false, "has_business_zones": false, "has_enterprise_zones": false,
		"two_factor_authentication_enabled": false,
		"created_on":                        p.User.CreatedOn,
	})
}

func (h *handlers) permissionGroups(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	api.List(w, auth.PermissionGroups)
}

// tokenView is a token as the API shows it; the value is never included after creation.
type tokenView struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Status     string         `json:"status"`
	IssuedOn   time.Time      `json:"issued_on"`
	ModifiedOn time.Time      `json:"modified_on"`
	ExpiresOn  *time.Time     `json:"expires_on,omitempty"`
	LastUsedOn *time.Time     `json:"last_used_on,omitempty"`
	Policies   []store.Policy `json:"policies"`
	Value      string         `json:"value,omitempty"`
	// Scope names the pools and Workers the token is limited to (none:
	// everything).
	Scope []string `json:"homeflare_scope,omitempty"`
}

func view(st *store.State, t store.Token, now time.Time) tokenView {
	return tokenView{
		ID: t.ID, Name: t.Name, Status: auth.TokenStatus(t, now),
		IssuedOn: t.IssuedOn, ModifiedOn: t.ModifiedOn, ExpiresOn: t.ExpiresOn,
		LastUsedOn: t.LastUsedOn, Policies: t.Policies, Scope: api.ScopeNames(st, t.Policies),
	}
}

func (h *handlers) listTokens(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var out []tokenView
	h.d.Store.View(func(st store.State) {
		for _, t := range st.Tokens {
			if t.UserID == p.User.ID {
				out = append(out, view(&st, t, h.d.Now()))
			}
		}
	})
	api.List(w, out)
}

func (h *handlers) getToken(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := r.PathValue("id")
	var found *tokenView
	h.d.Store.View(func(st store.State) {
		for _, t := range st.Tokens {
			if t.ID == id && t.UserID == p.User.ID {
				v := view(&st, t, h.d.Now())
				found = &v
			}
		}
	})
	if found == nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "Token not found")
		return
	}
	api.OK(w, http.StatusOK, found)
}

type createTokenRequest struct {
	Name      string         `json:"name"`
	Policies  []store.Policy `json:"policies"`
	ExpiresOn *time.Time     `json:"expires_on"`
}

func (h *handlers) createToken(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req createTokenRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if req.Name == "" || len(req.Policies) == 0 {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "name and at least one policy are required")
		return
	}
	for i := range req.Policies {
		pol := &req.Policies[i]
		if pol.Effect == "" {
			pol.Effect = "allow"
		}
		if pol.Effect != "allow" && pol.Effect != "deny" {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "policy effect must be allow or deny")
			return
		}
		if pol.ID == "" {
			pol.ID = auth.NewID()
		}
		for j, g := range pol.PermissionGroups {
			grp, ok := auth.FindGroup(g.ID)
			if !ok {
				grp, ok = auth.FindGroup(g.Name)
			}
			if !ok {
				api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "unknown permission group "+g.ID+g.Name)
				return
			}
			// A token can't grant more than its creator holds, where it
			// grants it.
			for _, perm := range grp.Permissions() {
				if pol.Effect == "allow" && !h.canGrant(p, perm, *pol) {
					api.Fail(w, http.StatusForbidden, api.CodeAuthError, "can't grant "+grp.Name+" there: your token lacks it")
					return
				}
			}
			pol.PermissionGroups[j] = store.PermissionRef{ID: grp.ID, Name: grp.Name}
		}
	}

	secret := auth.NewSecret()
	now := h.d.Now()
	tok := store.Token{
		ID: auth.NewID(), UserID: p.User.ID, Name: req.Name, Hash: auth.Hash(secret),
		Status: "active", Policies: req.Policies, IssuedOn: now, ModifiedOn: now, ExpiresOn: req.ExpiresOn,
	}
	if err := h.d.Store.Update(func(st *store.State) error {
		st.Tokens = append(st.Tokens, tok)
		return nil
	}); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, "save token: "+err.Error())
		return
	}
	var v tokenView
	h.d.Store.View(func(st store.State) { v = view(&st, tok, now) })
	v.Value = secret
	api.OK(w, http.StatusOK, v)
}

// canGrant reports whether p holds perm everywhere pol would grant it.
func (h *handlers) canGrant(p auth.Principal, perm auth.Permission, pol store.Policy) bool {
	ok := true
	h.d.Store.View(func(st store.State) {
		main := st.Account.ID
		sc := auth.PolicyScope(pol, main)
		if sc.All {
			ok = p.CanOn(perm, auth.Target{}, main)
			return
		}
		for _, a := range sc.Accounts {
			ok = ok && p.CanOn(perm, auth.Target{Account: a}, main)
		}
		for _, w := range sc.Workers {
			ok = ok && p.CanOn(perm, auth.Target{Account: api.AppAccount(&st, w), Worker: w}, main)
		}
	})
	return ok
}

func (h *handlers) deleteToken(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := r.PathValue("id")
	found := false
	err := h.d.Store.Update(func(st *store.State) error {
		kept := st.Tokens[:0]
		for _, t := range st.Tokens {
			if t.ID == id && t.UserID == p.User.ID {
				found = true
				continue
			}
			kept = append(kept, t)
		}
		st.Tokens = kept
		return nil
	})
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if !found {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "Token not found")
		return
	}
	api.OK(w, http.StatusOK, map[string]string{"id": id})
}

func (h *handlers) account() map[string]any {
	var a store.Account
	h.d.Store.View(func(st store.State) { a = st.Account })
	return map[string]any{
		"id": a.ID, "name": a.Name, "type": "standard", "created_on": a.CreatedOn,
		"settings": map[string]any{"enforce_twofactor": false},
	}
}

// Accounts are pools: a workerd pool runs many Workers together, and a
// Worker outside one is a celld pool, its own fleet, named after it. A pool's id (or name) as account_id scopes a
// request to the pool: Workers uploaded to a workerd pool run in it, and D1,
// KV and R2 made there belong to it. A pool of one takes only its Worker,
// and sees its storage and storage no Worker binds yet.
//
// Homeflare's original account id isn't listed but still works, for
// configs that name it: it sees everything, and a new Worker uploaded
// under it runs on HOMEFLARE_NEW_APP_RUNTIME.
func (h *handlers) accounts() []map[string]any {
	var out []map[string]any
	h.d.Store.View(func(st store.State) {
		for _, p := range st.Pools {
			out = append(out, map[string]any{
				"id": p.ID, "name": p.Name, "type": "standard", "created_on": p.CreatedOn,
				"settings":          map[string]any{"enforce_twofactor": false},
				"homeflare_pool":    p.Name,
				"homeflare_runtime": "workerd",
			})
		}
		for _, a := range st.Apps {
			if a.Runtime == store.PoolRuntime {
				continue
			}
			out = append(out, map[string]any{
				"id": store.FleetAccountID(a.Name), "name": a.Name, "type": "standard", "created_on": a.CreatedOn,
				"settings":          map[string]any{"enforce_twofactor": false},
				"homeflare_pool":    a.Name,
				"homeflare_worker":  a.Name,
				"homeflare_runtime": a.RuntimeName(),
			})
		}
	})
	return out
}

// fleetScope is the scope of a Worker's own account: "@<worker>", which no
// pool name can be (they start with a letter).
func fleetScope(app string) string { return "@" + app }

// scopeApp is the Worker a fleet scope is for ("" for any other scope).
func scopeApp(scope string) string {
	app, _ := strings.CutPrefix(scope, "@")
	if app == scope {
		return ""
	}
	return app
}

// scopePool is the pool of a pool scope ("" for any other scope): the pool
// storage made under it belongs to.
func scopePool(scope string) string {
	if strings.HasPrefix(scope, "@") {
		return ""
	}
	return scope
}

// accountPool resolves account_id to the request's scope: "" for
// Homeflare's original account (everything), a pool's name, or a fleet
// scope for a Worker's own account.
func (h *handlers) accountPool(id string) (string, bool) {
	var scope string
	ok := false
	h.d.Store.View(func(st store.State) {
		if id == st.Account.ID {
			ok = true
			return
		}
		if p := st.FindPool(id); p != nil {
			scope, ok = p.Name, true
			return
		}
		for _, a := range st.Apps {
			if a.Runtime != store.PoolRuntime && (store.FleetAccountID(a.Name) == id || a.Name == id) {
				scope, ok = fleetScope(a.Name), true
				return
			}
		}
	})
	return scope, ok
}

// requestPool is the request's pool ("" for Homeflare's account); it
// answers 404 for an unknown account.
func (h *handlers) requestPool(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("account_id")
	// celld_<name> is the celld pool of the Worker <name>, which a deploy
	// under it creates (CLOUDFLARE_ACCOUNT_ID=celld_blog).
	if app, isCelld := strings.CutPrefix(id, "celld_"); isCelld {
		return h.celldScope(w, app)
	}
	pool, ok := h.accountPool(id)
	// A pool's name works as its account id, and a Worker deployed under a
	// new one (CLOUDFLARE_ACCOUNT_ID=shop) creates the pool: Wrangler's
	// deploy starts with the account's /workers routes. A 32-hex id is
	// never a new pool's name, so a mistyped id stays an error.
	if !ok && strings.Contains(r.URL.Path, "/workers/") && !hexID.MatchString(id) && deploy.ValidPoolName(id) {
		if err := h.d.Deploy.EnsurePoolRecord(id); err == nil {
			pool, ok = h.accountPool(id)
		}
	}
	if !ok {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "Account not found")
	}
	return pool, ok
}

// celldScope is the scope of celld_<app>: the Worker's own, whether it
// exists yet or not, unless the name is a workerd pool's or a pool Worker's.
func (h *handlers) celldScope(w http.ResponseWriter, app string) (string, bool) {
	var msg string
	h.d.Store.View(func(st store.State) {
		switch a := st.FindApp(app); {
		case deploy.ValidApp(app) != nil:
			msg = deploy.ValidApp(app).Error()
		case st.FindPool(app) != nil:
			msg = fmt.Sprintf("%s is a workerd pool: use %s as the account ID", app, app)
		case a != nil && a.Runtime != "":
			msg = fmt.Sprintf("the Worker %s runs on %s, not in a celld pool: move it in its Settings first", app, a.RuntimeName())
		}
	})
	if msg != "" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, msg)
		return "", false
	}
	return fleetScope(app), true
}

// inScope reports whether something held by app or pool shows under the
// request's pool.
func inScope(scope, pool string, st store.State, app string) bool {
	if fleet := scopeApp(scope); fleet != "" {
		return pool == "" && (app == fleet || app == "")
	}
	if scope == "" || pool == scope {
		return true
	}
	if app != "" {
		if a := st.FindApp(app); a != nil && a.Runtime == store.PoolRuntime && a.Pool == scope {
			return true
		}
	}
	return false
}

func (h *handlers) listAccounts(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	api.List(w, h.visibleAccounts(p))
}

// visibleAccounts are the accounts a token reaches: all of them, those its
// resources name, and those of the Workers they name.
func (h *handlers) visibleAccounts(p auth.Principal) []map[string]any {
	all := h.accounts()
	var main string
	var sc auth.Scope
	reach := map[string]bool{}
	h.d.Store.View(func(st store.State) {
		main = st.Account.ID
		sc = p.ScopeOf(auth.AccountRead, main)
		for _, a := range sc.Accounts {
			reach[a] = true
		}
		for _, w := range sc.Workers {
			reach[api.AppAccount(&st, w)] = true
		}
	})
	if sc.All {
		return all
	}
	out := []map[string]any{}
	for _, a := range all {
		if reach[a["id"].(string)] {
			out = append(out, a)
		}
	}
	return out
}

func (h *handlers) getAccount(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if a := h.account(); a["id"] == r.PathValue("account_id") {
		if !p.CanOn(auth.AccountRead, auth.Target{}, a["id"].(string)) {
			api.Fail(w, http.StatusForbidden, api.CodeAuthError, "Authentication error: token lacks permission "+string(auth.AccountRead)+" for every pool and Worker")
			return
		}
		api.OK(w, http.StatusOK, a)
		return
	}
	for _, a := range h.visibleAccounts(p) {
		if a["id"] == r.PathValue("account_id") {
			api.OK(w, http.StatusOK, a)
			return
		}
	}
	api.Fail(w, http.StatusNotFound, api.CodeNotFound, "Account not found")
}

func (h *handlers) memberships(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var out []map[string]any
	for _, a := range h.visibleAccounts(p) {
		out = append(out, map[string]any{
			"id":      p.User.ID + "-" + a["id"].(string),
			"status":  "accepted",
			"account": map[string]any{"id": a["id"], "name": a["name"]},
			"roles":   []string{"Administrator"},
		})
	}
	api.List(w, out)
}

func (h *handlers) listScripts(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	scope, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	type script struct {
		ID         string    `json:"id"`
		CreatedOn  time.Time `json:"created_on"`
		ModifiedOn time.Time `json:"modified_on"`
		Etag       string    `json:"etag,omitempty"`
	}
	var out []script
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			cur, deployed := a.Current()
			if !deployed {
				continue // secrets set before the first deploy
			}
			if !inScope(scope, "", st, a.Name) {
				continue
			}
			out = append(out, script{ID: a.Name, CreatedOn: a.CreatedOn, ModifiedOn: a.ModifiedOn, Etag: cur.ID})
		}
	})
	api.List(w, out)
}

// Workers secrets, matching Cloudflare's script secrets API (what
// `wrangler secret put|list|delete` calls). Changing a secret redeploys the
// app's current build so it takes effect, as on Cloudflare.

type putSecretRequest struct {
	Name string `json:"name"`
	Text string `json:"text"`
	Type string `json:"type"`
}

func (h *handlers) scriptAccountOK(w http.ResponseWriter, r *http.Request) bool {
	_, ok := h.requestPool(w, r)
	return ok
}

func (h *handlers) listSecrets(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	list, ok := h.d.Deploy.ListSecrets(r.PathValue("script_name"))
	if !ok {
		api.Fail(w, http.StatusNotFound, api.CodeScriptNotFound, "This Worker doesn't exist")
		return
	}
	api.OK(w, http.StatusOK, orEmptySecrets(list))
}

func (h *handlers) getSecret(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	list, _ := h.d.Deploy.ListSecrets(r.PathValue("script_name"))
	for _, s := range list {
		if s.Name == r.PathValue("secret_name") {
			api.OK(w, http.StatusOK, s)
			return
		}
	}
	api.Fail(w, http.StatusNotFound, api.CodeNotFound, "Secret not found")
}

func (h *handlers) putSecret(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	var req putSecretRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if req.Type != "" && req.Type != "secret_text" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "only secret_text secrets are supported")
		return
	}
	res, err := h.d.Deploy.PutSecret(r.Context(), r.PathValue("script_name"), req.Name, req.Text)
	h.secretResponse(w, deploy.SecretInfo{Name: req.Name, Type: "secret_text"}, res, err)
}

func (h *handlers) deleteSecret(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	res, err := h.d.Deploy.DeleteSecret(r.Context(), r.PathValue("script_name"), r.PathValue("secret_name"))
	h.secretResponse(w, nil, res, err)
}

func (h *handlers) secretResponse(w http.ResponseWriter, result any, res *deploy.Result, err error) {
	var uerr deploy.UserError
	switch {
	case errors.Is(err, deploy.ErrNotFound):
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	case errors.As(err, &uerr):
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	case err != nil:
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	var msgs []api.Message
	if res != nil {
		msgs = append(msgs, api.Message{Code: 10102, Message: "redeployed as " + res.Deployment.ID})
		if res.StartErr != nil {
			msgs = append(msgs, api.Message{Code: 10100, Message: "starting the runtime failed: " + res.StartErr.Error()})
		}
	}
	api.OK(w, http.StatusOK, result, msgs...)
}

func orEmptySecrets(s []deploy.SecretInfo) []deploy.SecretInfo {
	if s == nil {
		return []deploy.SecretInfo{}
	}
	return s
}

// Workers custom domains, matching Cloudflare's /workers/domains API (what
// Wrangler uses for custom_domain routes). Exposure is Homeflare-specific:
// domains attached here keep their current exposure, or start internal.

type workerDomain struct {
	ID          string `json:"id"`
	ZoneID      string `json:"zone_id"`
	ZoneName    string `json:"zone_name"`
	Hostname    string `json:"hostname"`
	Service     string `json:"service"`
	Environment string `json:"environment"`
	CertID      string `json:"cert_id"`
	// Homeflare additions.
	Exposure string `json:"homeflare_exposure"`
	Status   string `json:"homeflare_status"`
}

func domainView(h store.Hostname) workerDomain {
	return workerDomain{
		ID: h.ID, ZoneID: h.ZoneID, ZoneName: h.ZoneName, Hostname: h.Name, Service: h.App,
		Environment: "production", Exposure: h.Exposure, Status: h.Status,
	}
}

func (h *handlers) edgeReady(w http.ResponseWriter, r *http.Request) bool {
	if !h.scriptAccountOK(w, r) {
		return false
	}
	if h.d.Edge == nil {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "custom domains aren't configured on this platform")
		return false
	}
	return true
}

func (h *handlers) listDomains(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.edgeReady(w, r) {
		return
	}
	q := r.URL.Query()
	out := []workerDomain{}
	for _, d := range h.d.Edge.List(q.Get("service")) {
		if q.Get("hostname") == "" || q.Get("hostname") == d.Name {
			out = append(out, domainView(d))
		}
	}
	api.List(w, out)
}

func (h *handlers) findDomain(id string) (store.Hostname, bool) {
	for _, d := range h.d.Edge.List("") {
		if d.ID == id {
			return d, true
		}
	}
	return store.Hostname{}, false
}

func (h *handlers) getDomain(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.edgeReady(w, r) {
		return
	}
	d, ok := h.findDomain(r.PathValue("domain_id"))
	if !ok {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "Domain not found")
		return
	}
	api.OK(w, http.StatusOK, domainView(d))
}

type attachDomainRequest struct {
	Hostname    string `json:"hostname"`
	Service     string `json:"service"`
	Environment string `json:"environment"`
	ZoneID      string `json:"zone_id"`
	ZoneName    string `json:"zone_name"`
}

func (h *handlers) attachDomain(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.edgeReady(w, r) {
		return
	}
	var req attachDomainRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	d, err := h.d.Edge.Put(r.Context(), req.Hostname, req.Service, "", "manual")
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, edge.ErrInUse) {
			status = http.StatusConflict
		}
		api.Fail(w, status, api.CodeInvalidRequest, err.Error())
		return
	}
	var msgs []api.Message
	if d.Status == "error" {
		msgs = append(msgs, api.Message{Code: 10103, Message: d.Error})
	}
	if d.Note != "" {
		msgs = append(msgs, api.Message{Code: 10104, Message: d.Note})
	}
	api.OK(w, http.StatusOK, domainView(d), msgs...)
}

func (h *handlers) detachDomain(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.edgeReady(w, r) {
		return
	}
	d, ok := h.findDomain(r.PathValue("domain_id"))
	if !ok {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "Domain not found")
		return
	}
	if err := h.d.Edge.Delete(r.Context(), d.Name); err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, nil)
}

var hexID = regexp.MustCompile(`^[0-9a-f]{32}$`)
