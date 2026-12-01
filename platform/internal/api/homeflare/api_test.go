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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/api/cloudflare"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/config"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

type fakeRuntime struct {
	deployed []runtime.DeployRequest
	ensured  []string
}

func (f *fakeRuntime) Deploy(_ context.Context, req runtime.DeployRequest) (runtime.DeployResult, error) {
	cfg, err := wrangler.Load(req.ProjectDir)
	if err != nil {
		return runtime.DeployResult{}, err
	}
	f.deployed = append(f.deployed, req)
	return runtime.DeployResult{RuntimeVersion: "abc123", Routes: cfg.Routes()}, nil
}
func (f *fakeRuntime) Ensure(_ context.Context, app string) error {
	f.ensured = append(f.ensured, app)
	return nil
}
func (f *fakeRuntime) Status(_ context.Context, app string) (runtime.AppStatus, error) {
	return runtime.AppStatus{App: app, Active: true, State: "active"}, nil
}

type env struct {
	t     *testing.T
	srv   *httptest.Server
	st    *store.Store
	rt    *fakeRuntime
	setup string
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
	d := &api.Deps{
		Config: config.Config{Domain: "homeflare.test", Bucket: "s3://fleet"},
		Store:  st, Runtime: rt, Now: time.Now,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	cloudflare.Register(mux, d)
	Register(mux, d)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, st: st, rt: rt, setup: setup}
}

type resp struct {
	Status  int
	Success bool            `json:"success"`
	Errors  []api.Message   `json:"errors"`
	Result  json.RawMessage `json:"result"`
	Info    *api.ResultInfo `json:"result_info"`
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
	r := e.json("POST", "/homeflare/v1/setup", "", map[string]string{"setup_token": e.setup, "username": "jason"})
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
	if r := e.json("POST", "/homeflare/v1/setup", "", map[string]string{"setup_token": "wrong", "username": "x"}); r.Status != 403 {
		t.Fatalf("bad setup token: status %d", r.Status)
	}
	e.setupAdmin()
	if r := e.json("POST", "/homeflare/v1/setup", "", map[string]string{"setup_token": e.setup, "username": "y"}); r.Status != 409 {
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
	r := e.do("GET", "/client/v4/accounts", tok, nil, "")
	var accts []map[string]any
	_ = json.Unmarshal(r.Result, &accts)
	if len(accts) != 1 || accts[0]["name"] != "Home" || r.Info == nil || r.Info.TotalCount != 1 {
		t.Fatalf("accounts: %s", r.Result)
	}
	id := accts[0]["id"].(string)
	if r := e.do("GET", "/client/v4/accounts/"+id, tok, nil, ""); !r.Success {
		t.Fatalf("get account: %+v", r)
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
		App        struct{ URL string }
		Routes     []wrangler.Route
	}
	_ = json.Unmarshal(r.Result, &res)
	if res.Deployment.RuntimeVersion != "abc123" || res.App.URL != "https://hello.homeflare.test" || len(res.Routes) != 1 {
		t.Fatalf("result: %s", r.Result)
	}
	if len(e.rt.ensured) != 1 || e.rt.deployed[0].VersionID != res.Deployment.ID {
		t.Fatalf("runtime calls: %+v %+v", e.rt.deployed, e.rt.ensured)
	}

	// Shows up as a Workers script via the Cloudflare API too.
	var accts []map[string]any
	_ = json.Unmarshal(e.do("GET", "/client/v4/accounts", tok, nil, "").Result, &accts)
	r = e.do("GET", "/client/v4/accounts/"+accts[0]["id"].(string)+"/workers/scripts", tok, nil, "")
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
