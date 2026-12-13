package mcp

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// OAuth 2.1 for MCP clients: discovery (RFC 9728, RFC 8414), dynamic client
// registration (RFC 7591), client ID metadata documents (cimd.go), the authorization code flow with PKCE (S256) and
// rotating refresh tokens. Signing in gives the client an ordinary API token
// (API Tokens lists it as "MCP: <client>"), so the API's permissions apply
// and deleting the token signs the client out.

const (
	scopeFull = "homeflare"
	scopeRead = "homeflare:read"

	codeTTL    = 5 * time.Minute
	accessTTL  = 24 * time.Hour
	refreshTTL = 90 * 24 * time.Hour
	maxClients = 50
)

// readGroups are the read-only permission groups.
var readGroups = []string{
	"a1b6f3c0e1d24f7f9a2b3c4d5e6f7001", "a1b6f3c0e1d24f7f9a2b3c4d5e6f7004", "a1b6f3c0e1d24f7f9a2b3c4d5e6f7005",
	"a1b6f3c0e1d24f7f9a2b3c4d5e6f7008", "a1b6f3c0e1d24f7f9a2b3c4d5e6f700a", "a1b6f3c0e1d24f7f9a2b3c4d5e6f700c",
	"a1b6f3c0e1d24f7f9a2b3c4d5e6f700e",
}

func policies(scope string) []store.Policy {
	groups := []string{auth.AdminGroupID}
	if scope == scopeRead {
		groups = readGroups
	}
	refs := make([]store.PermissionRef, len(groups))
	for i, g := range groups {
		pg, _ := auth.FindGroup(g)
		refs[i] = store.PermissionRef{ID: g, Name: pg.Name}
	}
	return []store.Policy{{ID: auth.NewID(), Effect: "allow", Resources: map[string]string{"com.cloudflare.api.account.*": "*"}, PermissionGroups: refs}}
}

// pendingCode is an authorization code waiting to be exchanged.
type pendingCode struct {
	clientID, redirectURI, challenge, userID, scope string
	expires                                         time.Time
}

type codes struct {
	mu sync.Mutex
	m  map[string]pendingCode
}

func (c *codes) put(code string, p pendingCode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]pendingCode{}
	}
	for k, v := range c.m {
		if time.Now().After(v.expires) {
			delete(c.m, k)
		}
	}
	c.m[code] = p
}

// take returns the code's request once.
func (c *codes) take(code string) (pendingCode, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.m[code]
	delete(c.m, code)
	return p, ok && time.Now().Before(p.expires)
}

// limiter slows password guessing on the sign-in page: after 10 failures
// in 15 minutes it refuses sign-ins until the window passes.
type limiter struct {
	mu       sync.Mutex
	failures []time.Time
}

func (l *limiter) blocked(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failures = slices.DeleteFunc(l.failures, func(t time.Time) bool { return now.Sub(t) > 15*time.Minute })
	return len(l.failures) >= 10
}

func (l *limiter) fail(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failures = append(l.failures, now)
}

// origin is the server's own origin as the client reached it.
func origin(r *http.Request) string {
	return "https://" + r.Host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (s *Server) protectedResource(w http.ResponseWriter, r *http.Request) {
	o := origin(r)
	writeJSON(w, 200, map[string]any{
		"resource": o + "/mcp", "authorization_servers": []string{o},
		"scopes_supported": []string{scopeFull, scopeRead}, "bearer_methods_supported": []string{"header"},
		"resource_name": "Homeflare",
	})
}

func (s *Server) authorizationServer(w http.ResponseWriter, r *http.Request) {
	o := origin(r)
	writeJSON(w, 200, map[string]any{
		"issuer": o, "authorization_endpoint": o + "/oauth/authorize", "token_endpoint": o + "/oauth/token",
		"registration_endpoint": o + "/oauth/register", "response_types_supported": []string{"code"},
		"grant_types_supported": []string{"authorization_code", "refresh_token"}, "code_challenge_methods_supported": []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"}, "scopes_supported": []string{scopeFull, scopeRead},
		"client_id_metadata_document_supported": true,
	})
}

// validRedirect accepts https URLs, and http only to this machine (local
// clients such as Claude Code).
func validRedirect(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Fragment != "" {
		return false
	}
	switch p.Scheme {
	case "https":
		return p.Host != ""
	case "http":
		h := p.Hostname()
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	}
	return false
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name         string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		oauthError(w, 400, "invalid_client_metadata", "the body isn't JSON")
		return
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
		oauthError(w, 400, "invalid_redirect_uri", "give from 1 to 10 redirect_uris")
		return
	}
	for _, u := range in.RedirectURIs {
		if !validRedirect(u) {
			oauthError(w, 400, "invalid_redirect_uri", "redirect URIs must be https, or http to localhost: "+u)
			return
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "MCP client"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	c := store.OAuthClient{ID: auth.NewID(), Name: name, RedirectURIs: in.RedirectURIs, CreatedOn: s.now()}
	if err := s.Store.Update(func(st *store.State) error { return addClient(st, c) }); err != nil {
		oauthError(w, 400, "invalid_client_metadata", err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{
		"client_id": c.ID, "client_name": c.Name, "redirect_uris": c.RedirectURIs, "client_id_issued_at": c.CreatedOn.Unix(),
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	})
}

// addClient adds c, or updates the client with its ID (a metadata
// document's), keeping the newest clients; ones holding a grant always stay.
func addClient(st *store.State, c store.OAuthClient) error {
	if i := slices.IndexFunc(st.OAuthClients, func(x store.OAuthClient) bool { return x.ID == c.ID }); i >= 0 {
		c.CreatedOn = st.OAuthClients[i].CreatedOn
		st.OAuthClients[i] = c
		return nil
	}
	held := map[string]bool{}
	for _, g := range st.OAuthGrants {
		held[g.ClientID] = true
	}
	for len(st.OAuthClients) >= maxClients {
		i := slices.IndexFunc(st.OAuthClients, func(c store.OAuthClient) bool { return !held[c.ID] })
		if i < 0 {
			return fmt.Errorf("too many MCP clients are signed in")
		}
		st.OAuthClients = slices.Delete(st.OAuthClients, i, i+1)
	}
	st.OAuthClients = append(st.OAuthClients, c)
	return nil
}

var authorizePage = template.Must(template.New("authorize").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sign in to Homeflare</title>
<style>
body{font:15px/1.5 system-ui,sans-serif;background:#111;color:#eee;display:grid;place-items:center;min-height:100vh;margin:0}
form{background:#1b1b1b;border:1px solid #333;border-radius:10px;padding:24px;width:min(360px,90vw)}
h1{font-size:18px;margin:0 0 4px}p{color:#aaa;margin:0 0 16px}label{display:block;margin:12px 0 4px;color:#ccc}
input,select{width:100%;box-sizing:border-box;padding:8px;border-radius:6px;border:1px solid #444;background:#111;color:#eee;font:inherit}
.row{display:flex;gap:8px;margin-top:20px}button{flex:1;padding:9px;border-radius:6px;border:1px solid #444;background:#222;color:#eee;font:inherit;cursor:pointer}
button.allow{background:#2f6b3f;border-color:#2f6b3f}.who{font-size:13px}.err{color:#f88;margin-top:12px}code{color:#ddd}
</style></head><body>
<form method="post" action="/oauth/authorize">
<h1>Allow {{.Client}} to use Homeflare?</h1>
{{if .Domain}}<p class="who">Published by <code>{{.Domain}}</code>, which vouches for this client's name and where it sends you back.</p>
{{else}}<p class="who">This name is the client's own claim: Homeflare can't check it. Allow it only if you just connected it.</p>{{end}}
<p>It will reach Homeflare's API through <code>{{.Host}}</code>, with the access you choose.</p>
{{range $k, $v := .Hidden}}<input type="hidden" name="{{$k}}" value="{{$v}}">{{end}}
<label for="u">Username</label><input id="u" name="username" autocomplete="username" required autofocus>
<label for="p">Password</label><input id="p" name="password" type="password" autocomplete="current-password" required>
<label for="s">Access</label><select id="s" name="access">
<option value="homeflare"{{if eq .Scope "homeflare"}} selected{{end}}>Everything (admin)</option>
<option value="homeflare:read"{{if eq .Scope "homeflare:read"}} selected{{end}}>Read only</option></select>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
<div class="row"><button name="decision" value="deny" formnovalidate>Deny</button><button class="allow" name="decision" value="allow">Allow</button></div>
</form></body></html>`))

// authorizeParams are the request's OAuth parameters, carried through the
// sign-in form.
var authorizeParams = []string{"response_type", "client_id", "redirect_uri", "code_challenge", "code_challenge_method", "state", "scope", "resource"}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", 400)
		return
	}
	p := map[string]string{}
	for _, k := range authorizeParams {
		p[k] = r.Form.Get(k)
	}
	var client *store.OAuthClient
	if isCIMD(p["client_id"]) {
		c, err := s.resolveCIMD(r.Context(), p["client_id"])
		if err != nil {
			http.Error(w, "Couldn't check the MCP client: "+err.Error(), 400)
			return
		}
		client = &c
	} else {
		s.Store.View(func(st store.State) {
			for _, c := range st.OAuthClients {
				if c.ID == p["client_id"] {
					client = &c
				}
			}
		})
	}
	// Without a known client and its redirect URI there's nowhere safe to
	// send an error.
	if client == nil || !slices.Contains(client.RedirectURIs, p["redirect_uri"]) {
		http.Error(w, "Unknown MCP client or redirect URI: connect the client again.", 400)
		return
	}
	back := func(q url.Values) {
		if p["state"] != "" {
			q.Set("state", p["state"])
		}
		u, _ := url.Parse(p["redirect_uri"])
		uq := u.Query()
		for k, v := range q {
			uq[k] = v
		}
		u.RawQuery = uq.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	}
	switch {
	case p["response_type"] != "code":
		back(url.Values{"error": {"unsupported_response_type"}})
		return
	case p["code_challenge"] == "" || p["code_challenge_method"] != "S256":
		back(url.Values{"error": {"invalid_request"}, "error_description": {"PKCE with S256 is required"}})
		return
	}
	scope := scopeFull
	if strings.Contains(" "+p["scope"]+" ", " "+scopeRead+" ") && !strings.Contains(" "+p["scope"]+" ", " "+scopeFull+" ") {
		scope = scopeRead
	}
	show := func(msg string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// form-action covers the redirect after Allow or Deny too, so the
		// client's redirect origin is allowed with the page's own.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'"+cspOrigin(p["redirect_uri"])+"; frame-ancestors 'none'")
		w.Header().Set("X-Frame-Options", "DENY")
		if msg != "" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_ = authorizePage.Execute(w, map[string]any{"Client": client.Name, "Domain": cimdHost(client.ID), "Host": r.Host, "Hidden": p, "Scope": scope, "Error": msg})
	}
	if r.Method != http.MethodPost {
		show("")
		return
	}
	if r.Form.Get("decision") != "allow" {
		back(url.Values{"error": {"access_denied"}})
		return
	}
	if a := r.Form.Get("access"); a == scopeRead || a == scopeFull {
		scope = a
	}
	now := s.now()
	if s.limit.blocked(now) {
		show("Too many failed sign-ins. Try again in 15 minutes.")
		return
	}
	var user *store.User
	s.Store.View(func(st store.State) {
		for _, u := range st.Users {
			if u.Username == r.Form.Get("username") {
				user = &u
			}
		}
	})
	if user == nil || user.PasswordHash == "" || !auth.CheckPassword(user.PasswordHash, r.Form.Get("password")) {
		s.limit.fail(now)
		time.Sleep(500 * time.Millisecond)
		show("Incorrect username or password.")
		return
	}
	if isCIMD(client.ID) {
		// Kept so its sign-in is listed, by name, and refreshes find it.
		if err := s.Store.Update(func(st *store.State) error { return addClient(st, *client) }); err != nil {
			show(err.Error())
			return
		}
	}
	code := auth.NewSecret()
	s.codes.put(code, pendingCode{clientID: client.ID, redirectURI: p["redirect_uri"], challenge: p["code_challenge"], userID: user.ID, scope: scope, expires: now.Add(codeTTL)})
	back(url.Values{"code": {code}})
}

// cspOrigin is " <origin>" of a redirect URI, for a CSP source list; ""
// when it has characters a source can't.
func cspOrigin(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" || strings.Trim(p.Host, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-:[]") != "" {
		return ""
	}
	return " " + p.Scheme + "://" + p.Host
}

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, 400, "invalid_request", "the body isn't a form")
		return
	}
	f := r.PostForm
	switch f.Get("grant_type") {
	case "authorization_code":
		p, ok := s.codes.take(f.Get("code"))
		switch {
		case !ok:
			oauthError(w, 400, "invalid_grant", "the code is unknown, used or expired")
			return
		case p.clientID != f.Get("client_id") || p.redirectURI != f.Get("redirect_uri"):
			oauthError(w, 400, "invalid_grant", "the code was issued to another client or redirect URI")
			return
		case subtle.ConstantTimeCompare([]byte(s256(f.Get("code_verifier"))), []byte(p.challenge)) != 1:
			oauthError(w, 400, "invalid_grant", "the code verifier doesn't match")
			return
		}
		s.issue(w, "", p.clientID, p.userID, p.scope)
	case "refresh_token":
		h := auth.Hash(f.Get("refresh_token"))
		var g *store.OAuthGrant
		var live bool
		now := s.now()
		s.Store.View(func(st store.State) {
			for _, x := range st.OAuthGrants {
				if subtle.ConstantTimeCompare([]byte(x.Hash), []byte(h)) == 1 {
					g = &x
				}
			}
			if g != nil {
				for _, t := range st.Tokens {
					live = live || (t.ID == g.TokenID && t.Status == "active")
				}
			}
		})
		switch {
		case g == nil || now.After(g.ExpiresOn) || g.ClientID != f.Get("client_id"):
			oauthError(w, 400, "invalid_grant", "the refresh token is unknown or expired")
			return
		case !live:
			// Its token was deleted or disabled on API Tokens: signed out.
			_ = s.Store.Update(func(st *store.State) error {
				st.OAuthGrants = slices.DeleteFunc(st.OAuthGrants, func(x store.OAuthGrant) bool { return x.ID == g.ID })
				return nil
			})
			oauthError(w, 400, "invalid_grant", "the sign-in was revoked")
			return
		}
		s.issue(w, g.ID, g.ClientID, g.UserID, g.Scope)
	default:
		oauthError(w, 400, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
}

// issue creates the client's API token and refresh token; for a refresh
// (grant set) the previous token goes.
func (s *Server) issue(w http.ResponseWriter, grant, clientID, userID, scope string) {
	now := s.now()
	access, refresh := auth.NewSecret(), auth.NewSecret()
	expires := now.Add(accessTTL)
	err := s.Store.Update(func(st *store.State) error {
		name := "MCP client"
		for _, c := range st.OAuthClients {
			if c.ID == clientID {
				name = c.Name
			}
		}
		t := store.Token{
			ID: auth.NewID(), UserID: userID, Name: "MCP: " + name, Hash: auth.Hash(access), Status: "active",
			Policies: policies(scope), IssuedOn: now, ModifiedOn: now, ExpiresOn: &expires,
		}
		if grant == "" {
			st.OAuthGrants = append(st.OAuthGrants, store.OAuthGrant{
				ID: auth.NewID(), Hash: auth.Hash(refresh), ClientID: clientID, UserID: userID, TokenID: t.ID,
				Scope: scope, CreatedOn: now, ExpiresOn: now.Add(refreshTTL),
			})
		} else {
			for i := range st.OAuthGrants {
				g := &st.OAuthGrants[i]
				if g.ID != grant {
					continue
				}
				old := g.TokenID
				st.Tokens = slices.DeleteFunc(st.Tokens, func(x store.Token) bool { return x.ID == old })
				g.Hash, g.TokenID, g.ExpiresOn = auth.Hash(refresh), t.ID, now.Add(refreshTTL)
			}
		}
		st.Tokens = append(st.Tokens, t)
		return nil
	})
	if err != nil {
		oauthError(w, 500, "server_error", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(accessTTL.Seconds()),
		"refresh_token": refresh, "scope": scope,
	})
}
