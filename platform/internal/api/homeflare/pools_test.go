package homeflare

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// A pool is an account: Workers uploaded under its id run in it, and what
// they bind (or what's made there) belongs to the pool, for any of its
// Workers to bind. Homeflare's own account sees everything; a Worker
// outside the pool can't bind the pool's resources.
func TestPoolAccounts(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if err := e.st.Update(func(st *store.State) error {
		st.Pools = append(st.Pools, store.Pool{ID: "pool0000000000000000000000000001", Name: "shop", Runtime: "workerd", Instances: 1})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var main string
	e.st.View(func(st store.State) { main = st.Account.ID })
	r := e.do("GET", "/client/v4/accounts", tok, nil, "")
	var accts []map[string]any
	_ = json.Unmarshal(r.Result, &accts)
	if len(accts) != 1 || accts[0]["homeflare_pool"] != "shop" {
		t.Fatalf("accounts: %s", r.Result)
	}
	pool := "/client/v4/accounts/pool0000000000000000000000000001"
	if r := e.do("GET", "/client/v4/accounts/nope/d1/database", tok, nil, ""); r.Status != 404 {
		t.Fatalf("unknown account: %d", r.Status)
	}

	r = e.json("POST", pool+"/d1/database", tok, map[string]string{"name": "orders"})
	var db struct {
		UUID string `json:"uuid"`
		Pool string `json:"homeflare_pool"`
	}
	if err := json.Unmarshal(r.Result, &db); err != nil || db.Pool != "shop" {
		t.Fatalf("create in pool: %s", r.Result)
	}

	meta := map[string]any{
		"main_module": "index.js", "compatibility_date": "2026-11-01",
		"bindings": []map[string]any{
			{"name": "DB", "type": "d1", "database_id": db.UUID},
			{"name": "FILES", "type": "r2_bucket", "bucket_name": "shop-files"},
		},
	}
	for _, app := range []string{"front", "admin"} {
		body, ct := scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
		if r := e.upload("PUT", pool+"/workers/scripts/"+app, tok, body, ct); !r.Success {
			t.Fatalf("upload %s: %+v", app, r.Errors)
		}
	}
	e.st.View(func(st store.State) {
		for _, app := range []string{"front", "admin"} {
			if a := st.FindApp(app); a == nil || a.Runtime != store.PoolRuntime || a.Pool != "shop" {
				t.Errorf("%s not in the pool: %+v", app, a)
			}
		}
		if b := st.FindR2("shop-files"); b == nil || b.Pool != "shop" || b.App != "" {
			t.Errorf("bucket made at deploy isn't the pool's: %+v", b)
		}
		if d := st.FindD1(db.UUID); d == nil || d.Pool != "shop" || d.App != "" {
			t.Errorf("database isn't the pool's: %+v", d)
		}
	})

	// The pool's account lists its Workers; Homeflare's lists all.
	var scripts []map[string]any
	_ = json.Unmarshal(e.do("GET", pool+"/workers/scripts", tok, nil, "").Result, &scripts)
	if len(scripts) != 2 {
		t.Fatalf("pool scripts: %v", scripts)
	}

	// A Worker on its own runtime can't bind the pool's database.
	body, ct := scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", "/client/v4/accounts/"+main+"/workers/scripts/loner", tok, body, ct); r.Success {
		t.Fatal("a Worker outside the pool bound its database")
	}
	// Nor is an existing Worker moved by uploading under a pool's account.
	body, ct = scriptUpload(t, map[string]any{"main_module": "index.js", "compatibility_date": "2026-11-01"}, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", "/client/v4/accounts/"+main+"/workers/scripts/solo", tok, body, ct); !r.Success {
		t.Fatalf("upload solo: %+v", r.Errors)
	}
	body, ct = scriptUpload(t, map[string]any{"main_module": "index.js", "compatibility_date": "2026-11-01"}, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", pool+"/workers/scripts/solo", tok, body, ct); r.Status != 409 {
		t.Fatalf("existing Worker under a pool: %d", r.Status)
	}

	// solo's own account: its scripts are solo's, storage it makes isn't a
	// pool's, and it takes no other Worker.
	own := "/client/v4/accounts/" + store.FleetAccountID("solo")
	scripts = nil
	_ = json.Unmarshal(e.do("GET", own+"/workers/scripts", tok, nil, "").Result, &scripts)
	if len(scripts) != 1 || scripts[0]["id"] != "solo" {
		t.Fatalf("own scripts: %v", scripts)
	}
	r = e.json("POST", own+"/d1/database", tok, map[string]string{"name": "solo-db"})
	db.Pool = ""
	if err := json.Unmarshal(r.Result, &db); err != nil || db.Pool != "" {
		t.Fatalf("create under a Worker's account: %s", r.Result)
	}
	var dbs []map[string]any
	_ = json.Unmarshal(e.do("GET", own+"/d1/database", tok, nil, "").Result, &dbs)
	for _, d := range dbs {
		if d["name"] == "orders" {
			t.Fatalf("a pool's database under a Worker's account: %v", dbs)
		}
	}
	body, ct = scriptUpload(t, map[string]any{"main_module": "index.js", "compatibility_date": "2026-11-01"}, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", own+"/workers/scripts/other", tok, body, ct); r.Status != 409 {
		t.Fatalf("another Worker under solo's account: %d", r.Status)
	}

	// celld:<name> makes a celld pool: a new Worker of that name runs on
	// celld, and nothing else goes there.
	newScript := func() (*bytes.Buffer, string) {
		return scriptUpload(t, map[string]any{"main_module": "index.js", "compatibility_date": "2026-11-01"}, map[string]string{"index.js": "export default {}"})
	}
	body, ct = newScript()
	if r := e.upload("PUT", "/client/v4/accounts/celld_blog/workers/scripts/blog", tok, body, ct); !r.Success {
		t.Fatalf("upload under celld_blog: %+v", r.Errors)
	}
	e.st.View(func(st store.State) {
		if a := st.FindApp("blog"); a == nil || a.Runtime != "" || a.Pool != "" {
			t.Errorf("blog isn't on celld: %+v", a)
		}
	})
	body, ct = newScript()
	if r := e.upload("PUT", "/client/v4/accounts/celld_blog/workers/scripts/other", tok, body, ct); r.Status != 409 {
		t.Fatalf("another Worker under celld_blog: %d", r.Status)
	}
	body, ct = newScript()
	if r := e.upload("PUT", "/client/v4/accounts/celld_shop/workers/scripts/shop", tok, body, ct); r.Success {
		t.Fatal("celld_shop for a workerd pool's name")
	}
}

// A Worker that moves into a pool brings its own D1 databases and R2 buckets:
// they become the pool's, as a deploy into the pool would make them.
func TestMoveIntoPoolTakesResources(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	var main string
	e.st.View(func(st store.State) { main = st.Account.ID })
	acct := "/client/v4/accounts/" + main
	r := e.json("POST", acct+"/d1/database", tok, map[string]string{"name": "games"})
	var db struct {
		UUID string `json:"uuid"`
	}
	_ = json.Unmarshal(r.Result, &db)
	meta := map[string]any{
		"main_module": "index.js", "compatibility_date": "2026-11-01",
		"bindings": []map[string]any{
			{"name": "DB", "type": "d1", "id": db.UUID},
			{"name": "FILES", "type": "r2_bucket", "bucket_name": "game-files"},
		},
	}
	body, ct := scriptUpload(t, meta, map[string]string{"index.js": "export default {}"})
	if r := e.upload("PUT", acct+"/workers/scripts/game", tok, body, ct); !r.Success {
		t.Fatalf("upload: %+v", r.Errors)
	}
	owner := func() (d1, r2 [2]string) {
		e.st.View(func(st store.State) {
			d := st.FindD1(db.UUID)
			b := st.FindR2("game-files")
			d1, r2 = [2]string{d.App, d.Pool}, [2]string{b.App, b.Pool}
		})
		return
	}
	if d1, r2 := owner(); d1 != [2]string{"game", ""} || r2 != [2]string{"game", ""} {
		t.Fatalf("before: d1 %v r2 %v", d1, r2)
	}
	if r := e.json("POST", "/homeflare/v1/apps/game/runtime", tok, map[string]string{"runtime": "pool:arcade"}); !r.Success {
		t.Fatalf("move: %+v", r.Errors)
	}
	if d1, r2 := owner(); d1 != [2]string{"", "arcade"} || r2 != [2]string{"", "arcade"} {
		t.Fatalf("after: d1 %v r2 %v", d1, r2)
	}
}

// "homeflare" names Homeflare's own account (the usage report's group for
// the Workers outside pools), so no pool takes it.
func TestPoolNameHomeflareReserved(t *testing.T) {
	e := newEnv(t)
	tok := e.setupAdmin()
	if r := e.json("POST", "/homeflare/v1/pools", tok, map[string]string{"name": "homeflare"}); r.Success {
		t.Fatal("made a pool named homeflare")
	}
	if r := e.json("POST", "/homeflare/v1/pools", tok, map[string]string{"name": "shop"}); !r.Success {
		t.Fatalf("shop: %+v", r.Errors)
	}
}
