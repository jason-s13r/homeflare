package homeflare

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/api/cloudflare"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/config"
	"github.com/jason-s13r/homeflare/platform/internal/deploy"
	"github.com/jason-s13r/homeflare/platform/internal/edge"
	"github.com/jason-s13r/homeflare/platform/internal/providers/proxy/caddy"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/secrets"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/workers"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

type fakeRuntime struct {
	mu       sync.Mutex
	deployed []runtime.DeployRequest
	ensured  []string
	d1       []string
	d1Apps   []string
	d1Files  []string
	queueOps []string
	features []string
}

func (f *fakeRuntime) Deploy(_ context.Context, req runtime.DeployRequest) (runtime.DeployResult, error) {
	cfg, err := wrangler.Load(req.ProjectDir)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	f.mu.Lock()
	f.deployed = append(f.deployed, req)
	f.mu.Unlock()
	return runtime.DeployResult{RuntimeVersion: "abc123", Routes: cfg.Routes()}, nil
}

// lastDeploy is the newest deploy and how many there were.
func (f *fakeRuntime) lastDeploy() (runtime.DeployRequest, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.deployed) == 0 {
		return runtime.DeployRequest{}, 0
	}
	return f.deployed[len(f.deployed)-1], len(f.deployed)
}
func (f *fakeRuntime) Ensure(_ context.Context, app string) error {
	f.ensured = append(f.ensured, app)
	return nil
}
func (f *fakeRuntime) Status(_ context.Context, app string) (runtime.AppStatus, error) {
	return runtime.AppStatus{App: app, Active: true, State: "active"}, nil
}
func (f *fakeRuntime) QueueOp(_ context.Context, app, queue, op string, limit int) (json.RawMessage, error) {
	f.queueOps = append(f.queueOps, app+" "+queue+" "+op)
	switch op {
	case "info":
		return json.RawMessage(`{"backlogCount":2,"backlogBytes":40,"oldestMessageTimestamp":1764900000000,"stored":2,"paused":false}`), nil
	case "peek":
		return json.RawMessage(`{"messages":[{"id":"m1","bodyBase64":"eyJpIjoxfQ==","contentType":"json","size":7,"enqueuedAt":1764900000000,"visibleAt":1764900000000,"attempts":0,"state":"visible"}]}`), nil
	}
	return json.RawMessage(`{"paused":true}`), nil
}
func (f *fakeRuntime) RuntimeFeatures() []string { return f.features }
func (f *fakeRuntime) D1Execute(_ context.Context, req runtime.DeployRequest, database, sql string) ([]map[string]any, error) {
	f.d1 = append(f.d1, database+": "+sql)
	f.d1Apps = append(f.d1Apps, req.App)
	if strings.HasPrefix(sql, "SELECT type, name, tbl_name") {
		return []map[string]any{{"type": "table", "name": "d1_migrations", "tbl_name": "d1_migrations", "sql": "CREATE TABLE d1_migrations (id INTEGER PRIMARY KEY, name TEXT)"}}, nil
	}
	return []map[string]any{{"name": "0001_init.sql"}}, nil
}
func (f *fakeRuntime) D1ExecuteFile(_ context.Context, req runtime.DeployRequest, database, path string) ([]map[string]any, error) {
	b, _ := os.ReadFile(path)
	f.d1Files = append(f.d1Files, req.App+" "+database+": "+string(b))
	return nil, nil
}

type env struct {
	t     *testing.T
	srv   *httptest.Server
	st    *store.Store
	rt    *fakeRuntime
	setup string
	edge  string // generated Caddy snippets
	deps  *api.Deps

	buildDir string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	setup := auth.NewSecret()
	if err := st.Update(func(s *store.State) error {
		s.Account = store.Account{ID: auth.NewID(), Name: "Home"}
		s.SetupHash = auth.Hash(setup)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRuntime{}
	buildDir := t.TempDir()
	cipher, err := secrets.New(secrets.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &api.Deps{
		Config: config.Config{Domain: "homeflare.test", Bucket: "s3://fleet"},
		Store:  st, Runtime: rt, Now: time.Now, Log: log,
		Deploy: &deploy.Service{Store: st, Runtime: rt, Cipher: cipher, Log: log, Now: time.Now, BuildDir: buildDir},
	}
	edgeDir := t.TempDir()
	d.Edge = &edge.Service{Store: st, Proxy: &caddy.Caddy{Dir: edgeDir}, Domain: "homeflare.test", Log: log, Now: time.Now}
	d.Deploy.Edge = d.Edge
	d.Workers = &workers.Builder{Assets: &workers.Assets{Dir: t.TempDir(), Key: []byte("test-key"), Now: time.Now}, Now: time.Now}
	mux := http.NewServeMux()
	cloudflare.Register(mux, d)
	Register(mux, d)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, st: st, rt: rt, setup: setup, edge: edgeDir, buildDir: buildDir, deps: d}
}

type resp struct {
	Status   int
	Success  bool            `json:"success"`
	Errors   []api.Message   `json:"errors"`
	Messages []api.Message   `json:"messages"`
	Result   json.RawMessage `json:"result"`
	Info     *api.ResultInfo `json:"result_info"`
}

func (e *env) do(method, path, token string, body io.Reader, ctype string) resp {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var out resp
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		e.t.Fatalf("%s %s: decode: %v", method, path, err)
	}
	out.Status = res.StatusCode
	return out
}

func (e *env) json(method, path, token string, v any) resp {
	b, _ := json.Marshal(v)
	return e.do(method, path, token, bytes.NewReader(b), "application/json")
}

// setupAdmin runs first-time setup and returns the admin token.
func (e *env) setupAdmin() string {
	r := e.json("POST", "/homeflare/v1/setup", "", map[string]string{"setup_token": e.setup, "username": "jason", "password": "correct horse battery"})
	if !r.Success {
		e.t.Fatalf("setup: %+v", r.Errors)
	}
	var res struct {
		Token struct{ Value string } `json:"token"`
	}
	_ = json.Unmarshal(r.Result, &res)
	return res.Token.Value
}

func TestSetupIsOneTime(t *testing.T) {
	e := newEnv(t)
	if r := e.json("POST", "/homeflare/v1/setup", "", map[string]string{"setup_token": "wrong", "username": "x", "password": "long enough pw"}); r.Status != 403 {
		t.Fatalf("bad setup token: status %d", r.Status)
	}
	e.setupAdmin()
	if r := e.json("POST", "/homeflare/v1/setup", "", map[string]string{"setup_token": e.setup, "username": "y", "password": "long enough pw"}); r.Status != 409 {
		t.Fatalf("second setup: status %d", r.Status)
	}
}

func TestVerifyMatchesCloudflare(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if r := e.do("GET", "/client/v4/user/tokens/verify", tok, nil, ""); r.Status != 200 || !r.Success {
		t.Fatalf("verify valid: %+v", r)
	}
	r := e.do("GET", "/client/v4/user/tokens/verify", "nope", nil, "")
	if r.Status != 401 || r.Success || len(r.Errors) != 1 || r.Errors[0].Code != api.CodeInvalidToken {
		t.Fatalf("verify invalid: %+v", r)
	}
}

func TestAuthErrors(t *testing.T) {
	e := newEnv(t)
	r := e.do("GET", "/client/v4/accounts", "", nil, "")
	if r.Status != 403 || r.Errors[0].Code != api.CodeAuthError {
		t.Fatalf("no token: %+v", r)
	}
}

func TestAccountsAndMemberships(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	// No pools or Workers: no accounts listed, but the original one works.
	r := e.do("GET", "/client/v4/accounts", tok, nil, "")
	if !r.Success || r.Info == nil || r.Info.TotalCount != 0 {
		t.Fatalf("accounts: %s", r.Result)
	}
	id := e.accountID(tok)
	if r := e.do("GET", "/client/v4/accounts/"+id, tok, nil, ""); !r.Success {
		t.Fatalf("get account: %+v", r)
	}
	// A Worker outside a pool gets its own account.
	body, ct := scriptUpload(t, map[string]any{"main_module": "index.js", "compatibility_date": "2026-11-01"}, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", "/client/v4/accounts/"+id+"/workers/scripts/solo", tok, body, ct); !r.Success {
		t.Fatalf("upload solo: %+v", r.Errors)
	}
	r = e.do("GET", "/client/v4/accounts", tok, nil, "")
	var accts []map[string]any
	_ = json.Unmarshal(r.Result, &accts)
	if len(accts) != 1 || accts[0]["name"] != "solo" || accts[0]["id"] != store.FleetAccountID("solo") {
		t.Fatalf("accounts: %s", r.Result)
	}
	if r := e.do("GET", "/client/v4/memberships", tok, nil, ""); !r.Success || r.Info.Count != 1 {
		t.Fatalf("memberships: %+v", r)
	}
}

func TestTokenLifecycleAndScopes(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()

	r := e.json("POST", "/client/v4/user/tokens", admin, map[string]any{
		"name": "read-only",
		"policies": []map[string]any{{
			"effect":            "allow",
			"resources":         map[string]string{"com.cloudflare.api.account.*": "*"},
			"permission_groups": []map[string]string{{"name": "Workers Scripts Read"}},
		}},
	})
	if !r.Success {
		t.Fatalf("create: %+v", r.Errors)
	}
	var created struct{ ID, Value string }
	_ = json.Unmarshal(r.Result, &created)
	if created.Value == "" {
		t.Fatal("value missing on create")
	}

	// The read-only token can list apps but not deploy or manage tokens.
	if r := e.do("GET", "/homeflare/v1/apps", created.Value, nil, ""); !r.Success {
		t.Fatalf("read-only list apps: %+v", r.Errors)
	}
	if r := e.do("POST", "/homeflare/v1/apps/x/deployments", created.Value, tarGz(t, nil), "application/gzip"); r.Status != 403 {
		t.Fatalf("read-only deploy: status %d", r.Status)
	}
	if r := e.do("GET", "/client/v4/user/tokens", created.Value, nil, ""); r.Status != 403 {
		t.Fatalf("read-only list tokens: status %d", r.Status)
	}

	// Listing never includes token values.
	r = e.do("GET", "/client/v4/user/tokens", admin, nil, "")
	if strings.Contains(string(r.Result), created.Value) || r.Info.Count != 2 {
		t.Fatalf("list: %s", r.Result)
	}

	// Revoke.
	if r := e.do("DELETE", "/client/v4/user/tokens/"+created.ID, admin, nil, ""); !r.Success {
		t.Fatalf("delete: %+v", r.Errors)
	}
	if r := e.do("GET", "/client/v4/user/tokens/verify", created.Value, nil, ""); r.Status != 401 {
		t.Fatalf("revoked token still verifies")
	}
}

func TestTokenCantExceedCreator(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	r := e.json("POST", "/client/v4/user/tokens", admin, map[string]any{
		"name":     "tokens",
		"policies": []map[string]any{{"permission_groups": []map[string]string{{"name": "API Tokens Write"}}}},
	})
	var tw struct{ Value string }
	_ = json.Unmarshal(r.Result, &tw)
	r = e.json("POST", "/client/v4/user/tokens", tw.Value, map[string]any{
		"name":     "escalate",
		"policies": []map[string]any{{"permission_groups": []map[string]string{{"name": "Homeflare Admin"}}}},
	})
	if r.Status != 403 {
		t.Fatalf("escalation allowed: %+v", r)
	}
}

func TestDeploy(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	body := tarGz(t, map[string]string{
		"wrangler.jsonc": `{"name": "hello", "main": "index.js", "routes": [{"pattern": "hello.example.com", "custom_domain": true}]}`,
		"index.js":       `export default { fetch() { return new Response("hi") } }`,
	})
	r := e.do("POST", "/homeflare/v1/apps/hello/deployments?env=", tok, body, "application/gzip")
	if !r.Success {
		t.Fatalf("deploy: %+v", r.Errors)
	}
	var res struct {
		Deployment store.Deployment
		App        struct {
			URL     string
			Secrets []string
		}
		Routes []wrangler.Route
	}
	_ = json.Unmarshal(r.Result, &res)
	if res.Deployment.RuntimeVersion != "abc123" || res.App.URL != "https://hello.homeflare.test" || len(res.Routes) != 1 {
		t.Fatalf("result: %s", r.Result)
	}
	if len(e.rt.ensured) != 1 || e.rt.deployed[0].VersionID != res.Deployment.ID {
		t.Fatalf("runtime calls: %+v %+v", e.rt.deployed, e.rt.ensured)
	}

	// Shows up as a Workers script via the Cloudflare API too.
	r = e.do("GET", "/client/v4/accounts/"+e.accountID(tok)+"/workers/scripts", tok, nil, "")
	if !strings.Contains(string(r.Result), `"id":"hello"`) {
		t.Fatalf("scripts: %s", r.Result)
	}
}

func TestDeployRejectsReservedAndUnsafe(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if r := e.do("POST", "/homeflare/v1/apps/api/deployments", tok, tarGz(t, nil), "application/gzip"); r.Status != 400 {
		t.Fatalf("reserved name: %d", r.Status)
	}
	if r := e.do("POST", "/homeflare/v1/apps/x/deployments", tok, tarGz(t, map[string]string{"../evil": "x"}), "application/gzip"); r.Status != 400 {
		t.Fatalf("path traversal: %d", r.Status)
	}
}

func tarGz(t *testing.T, files map[string]string) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	return &buf
}

func helloProject(t *testing.T) io.Reader {
	return tarGz(t, map[string]string{
		"wrangler.jsonc": `{"name": "hello", "main": "index.js"}`,
		"index.js":       `export default { fetch() { return new Response("hi") } }`,
	})
}

// accountID is Homeflare's original account (unlisted; sees everything).
func (e *env) accountID(tok string) string {
	var s struct {
		AccountID string `json:"account_id"`
	}
	_ = json.Unmarshal(e.do("GET", "/homeflare/v1/session", tok, nil, "").Result, &s)
	return s.AccountID
}

func TestSecretsRedeployAndStayHidden(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	base := "/client/v4/accounts/" + e.accountID(tok) + "/workers/scripts/hello/secrets"

	// Before the first deploy: stored, nothing redeployed.
	if r := e.json("PUT", base, tok, map[string]string{"name": "API_KEY", "text": "early", "type": "secret_text"}); !r.Success {
		t.Fatalf("put before deploy: %+v", r.Errors)
	}
	if len(e.rt.deployed) != 0 {
		t.Fatal("secret before first deploy shouldn't deploy")
	}
	if r := e.do("POST", "/homeflare/v1/apps/hello/deployments", tok, helloProject(t), "application/gzip"); !r.Success {
		t.Fatalf("deploy: %+v", r.Errors)
	}
	if got := e.rt.deployed[0].Secrets["API_KEY"]; got != "early" {
		t.Fatalf("first deploy secret = %q", got)
	}

	// Changing it redeploys the same build with the new value.
	if r := e.json("PUT", base, tok, map[string]string{"name": "API_KEY", "text": "rotated"}); !r.Success {
		t.Fatalf("put: %+v", r.Errors)
	}
	if n := len(e.rt.deployed); n != 2 || e.rt.deployed[1].Secrets["API_KEY"] != "rotated" {
		t.Fatalf("redeploy: %+v", e.rt.deployed)
	}

	r := e.do("GET", base, tok, nil, "")
	if !strings.Contains(string(r.Result), `"API_KEY"`) || strings.Contains(string(r.Result), "rotated") {
		t.Fatalf("list: %s", r.Result)
	}
	r = e.do("GET", "/homeflare/v1/apps/hello", tok, nil, "")
	if strings.Contains(string(r.Result), "ciphertext") || !strings.Contains(string(r.Result), `"secrets":["API_KEY"]`) {
		t.Fatalf("app view leaks or misses secrets: %s", r.Result)
	}

	if r := e.do("DELETE", base+"/API_KEY", tok, nil, ""); !r.Success {
		t.Fatalf("delete: %+v", r.Errors)
	}
	if _, ok := e.rt.deployed[2].Secrets["API_KEY"]; ok || len(e.rt.deployed) != 3 {
		t.Fatalf("delete should redeploy without the secret: %+v", e.rt.deployed)
	}
	if r := e.do("DELETE", base+"/API_KEY", tok, nil, ""); r.Status != 404 {
		t.Fatalf("delete missing: %d", r.Status)
	}
	if r := e.json("PUT", base, tok, map[string]string{"name": "bad-name", "text": "x"}); r.Status != 400 {
		t.Fatalf("bad name: %d", r.Status)
	}
}

func TestRollback(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	r1 := e.do("POST", "/homeflare/v1/apps/hello/deployments", tok, helloProject(t), "application/gzip")
	var first struct{ Deployment store.Deployment }
	_ = json.Unmarshal(r1.Result, &first)
	e.do("POST", "/homeflare/v1/apps/hello/deployments", tok, helloProject(t), "application/gzip")

	r := e.do("POST", "/homeflare/v1/apps/hello/deployments/"+first.Deployment.ID+"/rollback", tok, nil, "")
	if !r.Success {
		t.Fatalf("rollback: %+v", r.Errors)
	}
	var rb struct{ Deployment store.Deployment }
	_ = json.Unmarshal(r.Result, &rb)
	if rb.Deployment.Build != first.Deployment.Build || rb.Deployment.Source != "rollback" || rb.Deployment.ID == first.Deployment.ID {
		t.Fatalf("rollback deployment: %+v vs %+v", rb.Deployment, first.Deployment)
	}
	if r := e.do("POST", "/homeflare/v1/apps/hello/deployments/nope/rollback", tok, nil, ""); r.Status != 404 {
		t.Fatalf("unknown rollback: %d", r.Status)
	}
}

func TestLoginSessionAndCSRF(t *testing.T) {
	e := newEnv(t)
	if r := e.do("GET", "/homeflare/v1/status", "", nil, ""); !strings.Contains(string(r.Result), `"set_up":false`) {
		t.Fatalf("status: %s", r.Result)
	}
	e.setupAdmin()

	login := func(pw string) (*http.Response, error) {
		return http.Post(e.srv.URL+"/homeflare/v1/login", "application/json",
			strings.NewReader(`{"username":"jason","password":"`+pw+`"}`))
	}
	if res, _ := login("wrong password"); res.StatusCode != 401 {
		t.Fatalf("wrong password: %d", res.StatusCode)
	}
	res, err := login("correct horse battery")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("login: %v %v", err, res.StatusCode)
	}
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == api.SessionCookie {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie: %+v", cookie)
	}

	withCookie := func(method, path, origin string, body io.Reader) int {
		req, _ := http.NewRequest(method, e.srv.URL+path, body)
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if c := withCookie("GET", "/homeflare/v1/session", "", nil); c != 200 {
		t.Fatalf("session: %d", c)
	}
	if c := withCookie("GET", "/client/v4/user/tokens", "", nil); c != 200 {
		t.Fatalf("cookie on Cloudflare API: %d", c)
	}
	tokBody := `{"name":"x","policies":[{"permission_groups":[{"name":"Workers Scripts Read"}]}]}`
	if c := withCookie("POST", "/client/v4/user/tokens", "https://evil.example", strings.NewReader(tokBody)); c != 403 {
		t.Fatalf("cross-origin POST allowed: %d", c)
	}
	if c := withCookie("POST", "/client/v4/user/tokens", "", strings.NewReader(tokBody)); c != 403 {
		t.Fatalf("POST without Origin allowed: %d", c)
	}
	if c := withCookie("POST", "/client/v4/user/tokens", e.srv.URL, strings.NewReader(tokBody)); c != 200 {
		t.Fatalf("same-origin POST: %d", c)
	}
	if c := withCookie("POST", "/homeflare/v1/logout", e.srv.URL, nil); c != 200 {
		t.Fatalf("logout: %d", c)
	}
	if c := withCookie("GET", "/homeflare/v1/session", "", nil); c != 403 {
		t.Fatalf("session after logout: %d", c)
	}
}

func (e *env) sites() string {
	b, _ := os.ReadFile(filepath.Join(e.edge, "sites.caddy"))
	return string(b)
}

func TestAccountTokenVerify(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if r := e.do("GET", "/client/v4/accounts/"+e.accountID(tok)+"/tokens/verify", tok, nil, ""); !r.Success {
		t.Fatalf("verify: %+v", r.Errors)
	}
	if r := e.do("GET", "/client/v4/accounts/nope/tokens/verify", tok, nil, ""); r.Status != 404 {
		t.Fatalf("wrong account: %d", r.Status)
	}
	if r := e.do("GET", "/client/v4/accounts/"+e.accountID(tok)+"/tokens/verify", "bad", nil, ""); r.Status != 401 {
		t.Fatalf("bad token: %d", r.Status)
	}
}

func TestDomainsFromRoutesAndManual(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	body := tarGz(t, map[string]string{
		"wrangler.jsonc": `{"name": "hello", "main": "index.js", "routes": [{"pattern": "hello.example.com", "custom_domain": true}, "example.com/api/*"]}`,
		"index.js":       `export default { fetch() { return new Response("hi") } }`,
	})
	r := e.do("POST", "/homeflare/v1/apps/hello/deployments", tok, body, "application/gzip")
	if !r.Success {
		t.Fatalf("deploy: %+v", r.Errors)
	}
	if !strings.Contains(string(r.Result), "example.com/api/*") {
		t.Fatalf("expected a warning about the path route: %s", r.Result)
	}
	if !strings.Contains(e.sites(), "hello.example.com {") || !strings.Contains(e.sites(), "reverse_proxy homeflare-runtime-hello:8080") {
		t.Fatalf("sites.caddy:\n%s", e.sites())
	}

	// Manual domain via Homeflare's API.
	if r := e.json("PUT", "/homeflare/v1/domains/Extra.Example.com", tok, map[string]string{"app": "hello", "exposure": "internal"}); !r.Success {
		t.Fatalf("put: %+v", r.Errors)
	}
	if r := e.json("PUT", "/homeflare/v1/domains/pub.example.com", tok, map[string]string{"app": "hello", "exposure": "public"}); r.Status != 400 {
		t.Fatalf("public without a tunnel: %d", r.Status)
	}
	if r := e.json("PUT", "/homeflare/v1/domains/dash.homeflare.test", tok, map[string]string{"app": "hello"}); r.Status != 400 {
		t.Fatalf("reserved host: %d", r.Status)
	}
	var list []store.Hostname
	_ = json.Unmarshal(e.do("GET", "/homeflare/v1/apps/hello/domains", tok, nil, "").Result, &list)
	if len(list) != 2 {
		t.Fatalf("domains: %+v", list)
	}
	var app struct{ Domains []store.Hostname }
	_ = json.Unmarshal(e.do("GET", "/homeflare/v1/apps/hello", tok, nil, "").Result, &app)
	if len(app.Domains) != 2 {
		t.Fatalf("app view domains: %+v", app.Domains)
	}

	// Another app can't take a hostname that's in use.
	if r := e.do("POST", "/homeflare/v1/apps/other/deployments", tok, helloProject(t), "application/gzip"); !r.Success {
		t.Fatalf("deploy other: %+v", r.Errors)
	}
	if r := e.json("PUT", "/homeflare/v1/domains/extra.example.com", tok, map[string]string{"app": "other"}); r.Status != 409 {
		t.Fatalf("in use: %d %+v", r.Status, r.Errors)
	}

	if r := e.do("DELETE", "/homeflare/v1/domains/extra.example.com", tok, nil, ""); !r.Success {
		t.Fatalf("delete: %+v", r.Errors)
	}
	if strings.Contains(e.sites(), "extra.example.com") {
		t.Fatalf("still routed:\n%s", e.sites())
	}
	if r := e.do("DELETE", "/homeflare/v1/domains/extra.example.com", tok, nil, ""); r.Status != 404 {
		t.Fatalf("delete again: %d", r.Status)
	}
}

func TestWorkersDomainsCloudflareAPI(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if r := e.do("POST", "/homeflare/v1/apps/hello/deployments", tok, helloProject(t), "application/gzip"); !r.Success {
		t.Fatalf("deploy: %+v", r.Errors)
	}
	base := "/client/v4/accounts/" + e.accountID(tok) + "/workers/domains"
	r := e.json("PUT", base, tok, map[string]string{"hostname": "hello.example.com", "service": "hello", "environment": "production"})
	if !r.Success {
		t.Fatalf("attach: %+v", r.Errors)
	}
	var d struct {
		ID, Hostname, Service string
	}
	_ = json.Unmarshal(r.Result, &d)
	if d.ID == "" || d.Hostname != "hello.example.com" || d.Service != "hello" {
		t.Fatalf("attach result: %s", r.Result)
	}
	if r := e.do("GET", base+"?service=hello", tok, nil, ""); !strings.Contains(string(r.Result), d.ID) {
		t.Fatalf("list: %s", r.Result)
	}
	if r := e.do("GET", base+"/"+d.ID, tok, nil, ""); !r.Success {
		t.Fatalf("get: %+v", r.Errors)
	}
	if r := e.do("DELETE", base+"/"+d.ID, tok, nil, ""); !r.Success {
		t.Fatalf("detach: %+v", r.Errors)
	}
	if r := e.do("GET", base+"/"+d.ID, tok, nil, ""); r.Status != 404 {
		t.Fatalf("get after detach: %d", r.Status)
	}
}
