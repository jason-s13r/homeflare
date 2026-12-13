package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// setup is a Server with one user (jo / pw) and an API that answers
// GET /homeflare/v1/apps for admin tokens and checks tokens like the platform.
func setup(t *testing.T) (*Server, *httptest.Server) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := auth.HashPassword("pw")
	_ = st.Update(func(s *store.State) error {
		s.Account.ID = "acct1"
		s.Users = append(s.Users, store.User{ID: "u1", Username: "jo", PasswordHash: hash})
		return nil
	})
	mux := http.NewServeMux()
	deps := &api.Deps{Store: st, Now: time.Now}
	mux.HandleFunc("GET /homeflare/v1/apps", deps.Require(auth.WorkersScriptsRead, func(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
		api.OK(w, 200, []string{"hello"})
	}))
	mux.HandleFunc("DELETE /homeflare/v1/apps/{app}", deps.Require(auth.WorkersScriptsEdit, func(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
		api.OK(w, 200, nil)
	}))
	s := &Server{Store: st, API: mux, Version: "test"}
	s.Register(mux)
	ts := httptest.NewTLSServer(mux)
	t.Cleanup(ts.Close)
	return s, ts
}

func noRedirect(ts *httptest.Server) *http.Client {
	c := ts.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

func postJSON(t *testing.T, c *http.Client, u, tok string, body any) (*http.Response, map[string]any) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", u, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

// signIn runs registration, the sign-in form and the code exchange.
func signIn(t *testing.T, ts *httptest.Server, access string) map[string]any {
	c := noRedirect(ts)
	res, reg := postJSON(t, c, ts.URL+"/oauth/register", "", map[string]any{"client_name": "Claude", "redirect_uris": []string{"https://claude.ai/api/mcp/auth_callback"}})
	if res.StatusCode != 201 {
		t.Fatalf("register: %d %v", res.StatusCode, reg)
	}
	id := reg["client_id"].(string)
	verifier := "a-verifier-that-is-long-enough-for-pkce-0123456789"
	form := url.Values{
		"response_type": {"code"}, "client_id": {id}, "redirect_uri": {"https://claude.ai/api/mcp/auth_callback"},
		"code_challenge": {s256(verifier)}, "code_challenge_method": {"S256"}, "state": {"xyz"}, "scope": {"homeflare"},
		"username": {"jo"}, "password": {"pw"}, "decision": {"allow"}, "access": {access},
	}
	page, _ := c.Get(ts.URL + "/oauth/authorize?" + form.Encode())
	b, _ := io.ReadAll(page.Body)
	if page.StatusCode != 200 || !strings.Contains(string(b), "Allow Claude to use Homeflare?") {
		t.Fatalf("authorize page: %d %s", page.StatusCode, b)
	}
	// Browsers apply form-action to the redirect after Allow.
	if csp := page.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' https://claude.ai;") {
		t.Fatalf("CSP blocks the redirect back: %s", csp)
	}
	res, err := c.PostForm(ts.URL+"/oauth/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != 302 || loc.Query().Get("state") != "xyz" || loc.Query().Get("code") == "" {
		t.Fatalf("authorize: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	tr, err := c.PostForm(ts.URL+"/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "client_id": {id},
		"redirect_uri": {"https://claude.ai/api/mcp/auth_callback"}, "code_verifier": {verifier},
	})
	if err != nil {
		t.Fatal(err)
	}
	var tok map[string]any
	_ = json.NewDecoder(tr.Body).Decode(&tok)
	if tr.StatusCode != 200 || tok["access_token"] == nil {
		t.Fatalf("token: %d %v", tr.StatusCode, tok)
	}
	tok["client_id"] = id
	return tok
}

func TestDiscovery(t *testing.T) {
	_, ts := setup(t)
	res, _ := postJSON(t, ts.Client(), ts.URL+"/mcp", "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if res.StatusCode != 401 || !strings.Contains(res.Header.Get("WWW-Authenticate"), "/.well-known/oauth-protected-resource") {
		t.Fatalf("unauthenticated: %d %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}
	r, _ := ts.Client().Get(ts.URL + "/.well-known/oauth-authorization-server")
	var meta map[string]any
	_ = json.NewDecoder(r.Body).Decode(&meta)
	if !strings.HasSuffix(meta["token_endpoint"].(string), "/oauth/token") {
		t.Fatalf("metadata: %v", meta)
	}
}

func TestOAuthAndTools(t *testing.T) {
	s, ts := setup(t)
	tok := signIn(t, ts, "homeflare")
	access := tok["access_token"].(string)
	c := ts.Client()

	_, init := postJSON(t, c, ts.URL+"/mcp", access, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18"}})
	if init["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize: %v", init)
	}
	res, _ := postJSON(t, c, ts.URL+"/mcp", access, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if res.StatusCode != 202 {
		t.Fatalf("notification: %d", res.StatusCode)
	}
	_, list := postJSON(t, c, ts.URL+"/mcp", access, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if n := len(list["result"].(map[string]any)["tools"].([]any)); n != 3 {
		t.Fatalf("tools: %d", n)
	}
	call := func(name string, args map[string]any) (string, bool) {
		_, out := postJSON(t, c, ts.URL+"/mcp", access, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		r := out["result"].(map[string]any)
		return r["content"].([]any)[0].(map[string]any)["text"].(string), r["isError"].(bool)
	}
	if text, isErr := call("homeflare_get", map[string]any{"path": "/homeflare/v1/apps"}); isErr || !strings.Contains(text, `"hello"`) {
		t.Fatalf("get: %v %s", isErr, text)
	}
	if text, isErr := call("homeflare_get", map[string]any{"path": "/mcp"}); !isErr {
		t.Fatalf("outside the API: %s", text)
	}

	// The token shows on API Tokens under the client's name.
	var names []string
	s.Store.View(func(st store.State) {
		for _, x := range st.Tokens {
			names = append(names, x.Name)
		}
	})
	if len(names) != 1 || names[0] != "MCP: Claude" {
		t.Fatalf("tokens: %v", names)
	}

	// Refresh rotates both tokens; the old access token stops working.
	r, _ := c.PostForm(ts.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)}, "client_id": {tok["client_id"].(string)}})
	var fresh map[string]any
	_ = json.NewDecoder(r.Body).Decode(&fresh)
	if r.StatusCode != 200 {
		t.Fatalf("refresh: %d %v", r.StatusCode, fresh)
	}
	if res, _ := postJSON(t, c, ts.URL+"/mcp", access, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}); res.StatusCode != 401 {
		t.Fatalf("old token: %d", res.StatusCode)
	}
	r, _ = c.PostForm(ts.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)}, "client_id": {tok["client_id"].(string)}})
	if r.StatusCode != 400 {
		t.Fatalf("reused refresh token: %d", r.StatusCode)
	}

	// Deleting its token on API Tokens signs it out.
	_ = s.Store.Update(func(st *store.State) error { st.Tokens = nil; return nil })
	r, _ = c.PostForm(ts.URL+"/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {fresh["refresh_token"].(string)}, "client_id": {tok["client_id"].(string)}})
	if r.StatusCode != 400 {
		t.Fatalf("revoked: %d", r.StatusCode)
	}
}

func TestReadOnly(t *testing.T) {
	_, ts := setup(t)
	tok := signIn(t, ts, "homeflare:read")
	_, out := postJSON(t, ts.Client(), ts.URL+"/mcp", tok["access_token"].(string), map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "homeflare_request", "arguments": map[string]any{"method": "DELETE", "path": "/homeflare/v1/apps/hello"}}})
	r := out["result"].(map[string]any)
	if !r["isError"].(bool) || !strings.Contains(r["content"].([]any)[0].(map[string]any)["text"].(string), "HTTP 403") {
		t.Fatalf("read-only delete: %v", r)
	}
}

func TestBadSignIn(t *testing.T) {
	_, ts := setup(t)
	c := noRedirect(ts)
	_, reg := postJSON(t, c, ts.URL+"/oauth/register", "", map[string]any{"redirect_uris": []string{"http://localhost:3000/cb"}})
	form := url.Values{
		"response_type": {"code"}, "client_id": {reg["client_id"].(string)}, "redirect_uri": {"http://localhost:3000/cb"},
		"code_challenge": {"x"}, "code_challenge_method": {"S256"}, "username": {"jo"}, "password": {"wrong"}, "decision": {"allow"},
	}
	res, _ := c.PostForm(ts.URL+"/oauth/authorize", form)
	if res.StatusCode != 401 {
		t.Fatalf("wrong password: %d", res.StatusCode)
	}
	form.Set("redirect_uri", "https://evil.example/cb")
	if res, _ := c.PostForm(ts.URL+"/oauth/authorize", form); res.StatusCode != 400 {
		t.Fatalf("unregistered redirect: %d", res.StatusCode)
	}
	if res, _ := postJSON(t, c, ts.URL+"/oauth/register", "", map[string]any{"redirect_uris": []string{"http://evil.example/cb"}}); res.StatusCode != 400 {
		t.Fatalf("http redirect elsewhere: %d", res.StatusCode)
	}
}

func TestCustomAccess(t *testing.T) {
	s, ts := setup(t)
	_ = s.Store.Update(func(st *store.State) error {
		st.Pools = append(st.Pools, store.Pool{ID: "p1", Name: "shop"})
		return nil
	})
	c := noRedirect(ts)
	_, reg := postJSON(t, c, ts.URL+"/oauth/register", "", map[string]any{"client_name": "Claude", "redirect_uris": []string{"https://claude.ai/cb"}})
	verifier := "a-verifier-that-is-long-enough-for-pkce-0123456789"
	dns, _ := auth.FindGroup("DNS Read")
	form := url.Values{
		"response_type": {"code"}, "client_id": {reg["client_id"].(string)}, "redirect_uri": {"https://claude.ai/cb"},
		"code_challenge": {s256(verifier)}, "code_challenge_method": {"S256"},
		"username": {"jo"}, "password": {"pw"}, "decision": {"allow"}, "access": {"custom"}, "limits": {"1"},
	}
	page, _ := c.Get(ts.URL + "/oauth/authorize?" + form.Encode())
	b, _ := io.ReadAll(page.Body)
	if !strings.Contains(string(b), "Pool shop") || !strings.Contains(string(b), "DNS Read") {
		t.Fatalf("choices missing: %s", b)
	}
	// Nothing ticked: refused with a reason.
	if res, _ := c.PostForm(ts.URL+"/oauth/authorize", form); res.StatusCode != 401 {
		t.Fatalf("no groups: %d", res.StatusCode)
	}
	form.Set("group", dns.ID)
	form.Set("target", "a:p1")
	res, _ := c.PostForm(ts.URL+"/oauth/authorize", form)
	loc, _ := url.Parse(res.Header.Get("Location"))
	tr, _ := c.PostForm(ts.URL+"/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")},
		"client_id": {reg["client_id"].(string)}, "redirect_uri": {"https://claude.ai/cb"}, "code_verifier": {verifier}})
	if tr.StatusCode != 200 {
		t.Fatalf("token: %d", tr.StatusCode)
	}
	var tok store.Token
	s.Store.View(func(st store.State) { tok = st.Tokens[len(st.Tokens)-1] })
	pol := tok.Policies[0]
	if len(pol.PermissionGroups) != 1 || pol.PermissionGroups[0].ID != dns.ID || pol.Resources[auth.AccountResource+"p1"] != "*" || len(pol.Resources) != 1 {
		t.Fatalf("policy: %+v", pol)
	}
}
