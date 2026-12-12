package homeflare

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/store"
	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// scriptUpload builds a Wrangler-style multipart script upload.
func scriptUpload(t *testing.T, meta map[string]any, modules map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mb, _ := json.Marshal(meta)
	if err := mw.WriteField("metadata", string(mb)); err != nil {
		t.Fatal(err)
	}
	for name, body := range modules {
		fw, err := mw.CreateFormFile(name, name)
		if err != nil {
			t.Fatal(err)
		}
		fw.Write([]byte(body))
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func (e *env) upload(method, path, token string, body *bytes.Buffer, ctype string) resp {
	return e.do(method, path, token, body, ctype)
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}

func TestWranglerDeployFlow(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	acct := "/client/v4/accounts/" + e.accountID(tok)

	// Unknown Worker: Wrangler expects code 10007.
	r := e.do("GET", acct+"/workers/services/game", tok, nil, "")
	if r.Status != 404 || r.Errors[0].Code != 10007 {
		t.Fatalf("services before deploy: %d %+v", r.Status, r.Errors)
	}

	// Storage Wrangler provisions.
	if r := e.json("POST", acct+"/r2/buckets", tok, map[string]string{"name": "game-archive"}); !r.Success {
		t.Fatalf("r2 create: %+v", r.Errors)
	}
	if r := e.json("POST", acct+"/r2/buckets", tok, map[string]string{"name": "game-archive"}); r.Status != 409 {
		t.Fatalf("r2 create twice: %d", r.Status)
	}
	r = e.json("POST", acct+"/d1/database", tok, map[string]string{"name": "game"})
	var db struct{ UUID string }
	_ = json.Unmarshal(r.Result, &db)
	if !r.Success || db.UUID == "" {
		t.Fatalf("d1 create: %s", r.Result)
	}
	if r := e.do("GET", acct+"/d1/database/game", tok, nil, ""); !r.Success {
		t.Fatalf("d1 by name: %+v", r.Errors)
	}
	// SQL before any Worker binds the database goes to a holding Worker.
	if r := e.json("POST", acct+"/d1/database/"+db.UUID+"/query", tok, map[string]string{"sql": "SELECT 1"}); !r.Success {
		t.Fatalf("query unbound: %d %+v", r.Status, r.Errors)
	}
	holder := e.rt.d1Apps[0]
	if !strings.HasPrefix(holder, "d1-hold-") || e.rt.deployed[len(e.rt.deployed)-1].App != holder {
		t.Fatalf("holding Worker: %q, deployed %+v", holder, e.rt.deployed)
	}
	if hb, _ := os.ReadFile(filepath.Join(e.lastBuild(t, holder), "wrangler.json")); !strings.Contains(compact(hb), `"database_id":"`+db.UUID) {
		t.Fatalf("holding Worker config:\n%s", hb)
	}
	if r := e.json("POST", acct+"/d1/database/"+db.UUID+"/query", tok, map[string]string{"sql": "SELECT 2"}); !r.Success || len(e.rt.deployed) != 1 {
		t.Fatalf("second query redeployed the holder: %d deploys %+v", len(e.rt.deployed), r.Errors)
	}

	// Assets: session, upload, completion token.
	files := map[string]string{"/index.html": "<h1>hi</h1>", "/app.js": "console.log(1)"}
	manifest := map[string]any{}
	for p, c := range files {
		manifest[p] = map[string]any{"hash": hash(c), "size": len(c)}
	}
	r = e.json("POST", acct+"/workers/scripts/game/assets-upload-session", tok, map[string]any{"manifest": manifest})
	var sess struct {
		JWT     string     `json:"jwt"`
		Buckets [][]string `json:"buckets"`
	}
	_ = json.Unmarshal(r.Result, &sess)
	if !r.Success || len(sess.Buckets) != 1 || len(sess.Buckets[0]) != 2 {
		t.Fatalf("assets session: %s", r.Result)
	}
	var ab bytes.Buffer
	mw := multipart.NewWriter(&ab)
	for _, c := range files {
		fw, _ := mw.CreateFormFile(hash(c), hash(c))
		fw.Write([]byte(base64.StdEncoding.EncodeToString([]byte(c))))
	}
	mw.Close()
	if r := e.do("POST", acct+"/workers/assets/upload?base64=true", tok, &ab, mw.FormDataContentType()); r.Status != 401 {
		t.Fatalf("assets upload with an API token instead of the session JWT: %d", r.Status)
	}
	ab.Reset()
	mw = multipart.NewWriter(&ab)
	for _, c := range files {
		fw, _ := mw.CreateFormFile(hash(c), hash(c))
		fw.Write([]byte(base64.StdEncoding.EncodeToString([]byte(c))))
	}
	mw.Close()
	r = e.do("POST", acct+"/workers/assets/upload?base64=true", sess.JWT, &ab, mw.FormDataContentType())
	var done struct{ JWT string }
	_ = json.Unmarshal(r.Result, &done)
	if r.Status != 201 || done.JWT == "" {
		t.Fatalf("assets upload: %d %s", r.Status, r.Result)
	}

	// The script upload.
	meta := map[string]any{
		"main_module": "index.js", "compatibility_date": "2026-10-01",
		"bindings": []map[string]any{
			{"name": "ROOMS", "type": "durable_object_namespace", "class_name": "Room"},
			{"name": "DB", "type": "d1", "id": db.UUID},
			{"name": "ARCHIVE", "type": "r2_bucket", "bucket_name": "game-archive"},
			{"name": "KEEP_DAYS", "type": "plain_text", "text": "30"},
			{"name": "LIMITS", "type": "json", "json": map[string]any{"max": 4}},
			{"name": "TOKEN", "type": "secret_text", "text": "s3cret"},
			{"name": "ASSETS", "type": "assets"},
		},
		"migrations": map[string]any{"new_tag": "v2", "steps": []map[string]any{
			{"new_sqlite_classes": []string{"Room"}}, {"new_sqlite_classes": []string{"Lobby"}},
		}},
		"assets": map[string]any{"jwt": done.JWT, "config": map[string]any{"not_found_handling": "single-page-application", "run_worker_first": []string{"/api/*"}}},
	}
	body, ct := scriptUpload(t, meta, map[string]string{"index.js": "export default {}", "index.js.map": "{}"})
	r = e.upload("PUT", acct+"/workers/scripts/game?excludeScript=true", tok, body, ct)
	if !r.Success {
		t.Fatalf("script upload: %+v", r.Errors)
	}
	var up struct {
		DeploymentID string `json:"deployment_id"`
		MigrationTag string `json:"migration_tag"`
	}
	_ = json.Unmarshal(r.Result, &up)
	if len(up.DeploymentID) != 32 || up.MigrationTag != "v2" {
		t.Fatalf("upload result: %s", r.Result)
	}

	// What the runtime received: a Wrangler project.
	dep := e.rt.deployed[len(e.rt.deployed)-1]
	if dep.Secrets["TOKEN"] != "s3cret" {
		t.Fatalf("secret from the upload not applied: %+v", dep.Secrets)
	}
	cfg, err := wrangler.Load(dep.ProjectDir)
	if err == nil {
		t.Fatal("expected the build dir to be cleaned up after deploy")
	}
	_ = cfg
	b, err := os.ReadFile(filepath.Join(e.lastBuild(t, "game"), "wrangler.json"))
	if err != nil {
		t.Fatal(err)
	}
	var gen map[string]any
	_ = json.Unmarshal(b, &gen)
	for _, want := range []string{`"database_id":"` + db.UUID, `"bucket_name":"game-archive"`, `"class_name":"Room"`, `"KEEP_DAYS":"30"`, `"new_sqlite_classes":["Room","Lobby"]`, `"run_worker_first":["/api/*"]`, `"directory":"assets"`, `"binding":"ASSETS"`} {
		if !strings.Contains(compact(b), want) {
			t.Errorf("generated config lacks %s:\n%s", want, b)
		}
	}
	if html, err := os.ReadFile(filepath.Join(e.lastBuild(t, "game"), "assets", "index.html")); err != nil || string(html) != "<h1>hi</h1>" {
		t.Fatalf("asset not in build: %q %v", html, err)
	}

	// Now Wrangler's lookups succeed.
	r = e.do("GET", acct+"/workers/services/game", tok, nil, "")
	if !r.Success || !strings.Contains(string(r.Result), `"migration_tag":"v2"`) {
		t.Fatalf("services: %s", r.Result)
	}
	r = e.do("GET", acct+"/workers/scripts/game/settings", tok, nil, "")
	if !strings.Contains(string(r.Result), `"type":"d1"`) || strings.Contains(string(r.Result), "s3cret") {
		t.Fatalf("settings: %s", r.Result)
	}
	if r := e.do("GET", acct+"/workers/workers/game", tok, nil, ""); !strings.Contains(string(r.Result), `"url":"https://game.homeflare.test"`) {
		t.Fatalf("worker: %s", r.Result)
	}

	// Second upload through the versions API: inherited D1 binding, kept
	// vars, kept assets, no new migrations.
	meta2 := map[string]any{
		"main_module": "index.js", "compatibility_date": "2026-10-01", "keep_bindings": []string{"plain_text", "json"},
		"bindings": []map[string]any{
			{"name": "ROOMS", "type": "durable_object_namespace", "class_name": "Room"},
			{"name": "DB", "type": "inherit"},
			{"name": "ARCHIVE", "type": "r2_bucket", "bucket_name": "game-archive"},
		},
		"keep_assets": true,
	}
	body, ct = scriptUpload(t, meta2, map[string]string{"index.js": "export default {} // v2"})
	r = e.upload("POST", acct+"/workers/scripts/game/versions?bindings_inherit=strict", tok, body, ct)
	if !r.Success {
		t.Fatalf("version upload: %+v", r.Errors)
	}
	var ver struct{ ID string }
	_ = json.Unmarshal(r.Result, &ver)
	b, _ = os.ReadFile(filepath.Join(e.lastBuild(t, "game"), "wrangler.json"))
	for _, want := range []string{`"database_id":"` + db.UUID, `"KEEP_DAYS":"30"`, `"tag":"v2"`, `"directory":"assets"`} {
		if !strings.Contains(compact(b), want) {
			t.Errorf("second config lacks %s:\n%s", want, b)
		}
	}
	if r := e.json("POST", acct+"/workers/scripts/game/deployments", tok, map[string]any{
		"strategy": "percentage", "versions": []map[string]any{{"version_id": ver.ID, "percentage": 100}},
	}); !r.Success {
		t.Fatalf("deployment: %+v", r.Errors)
	}

	// The first deploy that binds it took the held data and removed the
	// holding Worker.
	if len(e.rt.d1Files) != 1 || !strings.HasPrefix(e.rt.d1Files[0], "game game: ") || !strings.Contains(e.rt.d1Files[0], "CREATE TABLE d1_migrations") {
		t.Fatalf("adopted data: %q", e.rt.d1Files)
	}
	e.st.View(func(st store.State) {
		if st.FindApp(holder) != nil || st.FindD1(db.UUID).Holder != "" {
			t.Errorf("holding Worker left behind: %+v", *st.FindD1(db.UUID))
		}
	})

	// D1 SQL now goes to the bound Worker's runtime.
	r = e.json("POST", acct+"/d1/database/"+db.UUID+"/query", tok, map[string]string{"sql": "SELECT name FROM d1_migrations"})
	last := len(e.rt.d1) - 1
	if !r.Success || !strings.Contains(string(r.Result), "0001_init.sql") || e.rt.d1[last] != "game: SELECT name FROM d1_migrations" || e.rt.d1Apps[last] != "game" {
		t.Fatalf("query: %s %v", r.Result, e.rt.d1)
	}
	// Bound storage can't be deleted or taken by another Worker.
	if r := e.do("DELETE", acct+"/d1/database/"+db.UUID, tok, nil, ""); r.Status != 409 {
		t.Fatalf("delete bound d1: %d", r.Status)
	}
	body, ct = scriptUpload(t, map[string]any{"main_module": "index.js", "bindings": []map[string]any{{"name": "DB", "type": "d1", "id": db.UUID}}}, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/other", tok, body, ct); r.Status != 400 || !strings.Contains(r.Errors[0].Message, "belongs to the Worker") {
		t.Fatalf("other Worker binding the same db: %d %+v", r.Status, r.Errors)
	}
	// Unsupported bindings are named.
	body, ct = scriptUpload(t, map[string]any{"main_module": "index.js", "bindings": []map[string]any{{"name": "VEC", "type": "vectorize"}}}, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/other", tok, body, ct); r.Status != 400 || !strings.Contains(r.Errors[0].Message, "VEC (vectorize)") {
		t.Fatalf("unsupported binding: %d %+v", r.Status, r.Errors)
	}
	// Cron triggers redeploy with the crons.
	n := len(e.rt.deployed)
	if r := e.json("PUT", acct+"/workers/scripts/game/schedules", tok, []map[string]string{{"cron": "*/5 * * * *"}}); !r.Success || len(e.rt.deployed) != n+1 {
		t.Fatalf("schedules: %+v (deploys %d -> %d)", r.Errors, n, len(e.rt.deployed))
	}
	if c := e.rt.deployed[len(e.rt.deployed)-1].Crons; c == nil || (*c)[0] != "*/5 * * * *" {
		t.Fatalf("crons not passed to the runtime: %v", c)
	}

	// Versions and deployments, newest first, as wrangler rollback reads them.
	r = e.do("GET", acct+"/workers/scripts/game/deployments", tok, nil, "")
	var deps struct {
		Deployments []struct {
			Versions []struct {
				VersionID string `json:"version_id"`
			} `json:"versions"`
		} `json:"deployments"`
	}
	_ = json.Unmarshal(r.Result, &deps)
	if len(deps.Deployments) != 3 {
		t.Fatalf("deployments: %s", r.Result)
	}
	first := deps.Deployments[2].Versions[0].VersionID
	// The newest version lists its bindings, Durable Objects with their
	// namespace (Wrangler's containers step looks them up there).
	r = e.do("GET", acct+"/workers/scripts/game/versions/"+deps.Deployments[0].Versions[0].VersionID, tok, nil, "")
	var newest struct {
		Resources struct {
			Bindings []map[string]any `json:"bindings"`
		} `json:"resources"`
	}
	_ = json.Unmarshal(r.Result, &newest)
	foundNS := false
	for _, b := range newest.Resources.Bindings {
		if b["type"] == "durable_object_namespace" && b["class_name"] == "Room" {
			foundNS = b["namespace_id"] != nil && b["namespace_id"] != ""
		}
	}
	if !foundNS {
		t.Fatalf("newest version's Durable Object binding has no namespace_id: %s", r.Result)
	}
	if r := e.do("GET", acct+"/workers/scripts/game/versions/"+first, tok, nil, ""); !r.Success {
		t.Fatalf("version: %+v", r.Errors)
	}
	if r := e.json("POST", acct+"/workers/scripts/game/deployments", tok, map[string]any{
		"versions": []map[string]any{{"version_id": first, "percentage": 100}},
	}); !r.Success || e.rt.deployed[len(e.rt.deployed)-1].ProjectDir == "" {
		t.Fatalf("rollback: %+v", r.Errors)
	}
	if r := e.json("POST", acct+"/workers/scripts/game/deployments", tok, map[string]any{
		"versions": []map[string]any{{"version_id": first, "percentage": 50}, {"version_id": ver.ID, "percentage": 50}},
	}); r.Status != 400 {
		t.Fatalf("traffic split: %d", r.Status)
	}
}

// lastBuild extracts the app's newest stored build and returns its directory.
func (e *env) lastBuild(t *testing.T, app string) string {
	t.Helper()
	var build string
	e.st.View(func(st store.State) {
		if a := st.FindApp(app); a != nil {
			d, _ := a.Current()
			build = d.Build
		}
	})
	f, err := os.Open(filepath.Join(e.buildDir, app, build+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dir := t.TempDir()
	if err := untar(f, dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func untar(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		p := filepath.Join(dir, h.Name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return err
		}
	}
}

func compact(b []byte) string {
	var buf bytes.Buffer
	if json.Compact(&buf, b) != nil {
		return string(b)
	}
	return buf.String()
}

var _ = http.StatusOK

// An assets-only Worker (`assets` and no `main` in its config): Wrangler's
// upload has no main_module and no modules.
func TestWranglerDeployAssetsOnly(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	acct := "/client/v4/accounts/" + e.accountID(tok)

	// No main_module and no assets: still refused.
	body, ct := scriptUpload(t, map[string]any{"compatibility_date": "2026-10-01"}, nil)
	if r := e.upload("PUT", acct+"/workers/scripts/site", tok, body, ct); r.Success || !strings.Contains(r.Errors[0].Message, "no main_module") {
		t.Fatalf("upload with neither main_module nor assets: %+v", r.Errors)
	}

	page := "<h1>puzzle</h1>"
	manifest := map[string]any{"/index.html": map[string]any{"hash": hash(page), "size": len(page)}}
	r := e.json("POST", acct+"/workers/scripts/site/assets-upload-session", tok, map[string]any{"manifest": manifest})
	var sess struct{ JWT string }
	_ = json.Unmarshal(r.Result, &sess)
	var ab bytes.Buffer
	mw := multipart.NewWriter(&ab)
	fw, _ := mw.CreateFormFile(hash(page), hash(page))
	fw.Write([]byte(base64.StdEncoding.EncodeToString([]byte(page))))
	mw.Close()
	r = e.do("POST", acct+"/workers/assets/upload?base64=true", sess.JWT, &ab, mw.FormDataContentType())
	var done struct{ JWT string }
	_ = json.Unmarshal(r.Result, &done)
	if done.JWT == "" {
		t.Fatalf("assets upload: %d %s", r.Status, r.Result)
	}

	body, ct = scriptUpload(t, map[string]any{
		"compatibility_date": "2026-10-01",
		"assets":             map[string]any{"jwt": done.JWT, "config": map[string]any{"html_handling": "auto-trailing-slash"}},
	}, nil)
	if r := e.upload("PUT", acct+"/workers/scripts/site", tok, body, ct); !r.Success {
		t.Fatalf("assets-only upload: %+v", r.Errors)
	}
	b, err := os.ReadFile(filepath.Join(e.lastBuild(t, "site"), "wrangler.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"main"`) || !strings.Contains(compact(b), `"directory":"assets"`) {
		t.Fatalf("generated config:\n%s", b)
	}
	if html, err := os.ReadFile(filepath.Join(e.lastBuild(t, "site"), "assets", "index.html")); err != nil || string(html) != page {
		t.Fatalf("asset not in build: %q %v", html, err)
	}

	// A redeploy with unchanged assets keeps them.
	body, ct = scriptUpload(t, map[string]any{"compatibility_date": "2026-10-01", "keep_assets": true}, nil)
	if r := e.upload("PUT", acct+"/workers/scripts/site", tok, body, ct); !r.Success {
		t.Fatalf("assets-only redeploy: %+v", r.Errors)
	}
	if _, err := os.Stat(filepath.Join(e.lastBuild(t, "site"), "assets", "index.html")); err != nil {
		t.Fatal(err)
	}
}

// Wrangler's workers_dev: false turns off <app>.<domain>; custom domains stay.
func TestWorkersDevOff(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	acct := "/client/v4/accounts/" + e.accountID(tok)
	body, ct := scriptUpload(t, map[string]any{"main_module": "index.js"}, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/site", tok, body, ct); !r.Success {
		t.Fatalf("upload: %+v", r.Errors)
	}
	rules := func() string {
		b, _ := os.ReadFile(filepath.Join(e.edge, "rules.caddy"))
		return string(b)
	}
	off := "host site.homeflare.test\n\tpath *\n}\nhandle @hf_rule_0 {\n\trespond \"Not found\" 404"
	if strings.Contains(rules(), "site.homeflare.test") {
		t.Fatalf("default domain off before Wrangler said so:\n%s", rules())
	}
	r := e.json("POST", acct+"/workers/scripts/site/subdomain", tok, map[string]any{"enabled": false, "previews_enabled": false})
	if !r.Success || !strings.Contains(string(r.Result), `"enabled":false`) || !strings.Contains(rules(), off) {
		t.Fatalf("off: %s\n%s", r.Result, rules())
	}
	if r := e.do("GET", acct+"/workers/scripts/site/subdomain", tok, nil, ""); !strings.Contains(string(r.Result), `"enabled":false`) {
		t.Fatalf("GET after off: %s", r.Result)
	}
	r = e.json("POST", acct+"/workers/scripts/site/subdomain", tok, map[string]any{"enabled": true})
	if !r.Success || strings.Contains(rules(), "site.homeflare.test") {
		t.Fatalf("on again: %s\n%s", r.Result, rules())
	}
	if r := e.json("POST", acct+"/workers/scripts/nope/subdomain", tok, map[string]any{"enabled": false}); r.Status != 404 {
		t.Fatalf("unknown Worker: %d", r.Status)
	}
}
