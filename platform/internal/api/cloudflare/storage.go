package cloudflare

// D1 databases and R2 buckets. On celld their data lives in the fleet of the
// one Worker that binds them, so Homeflare keeps a registry (names, ids and
// which Worker owns each) and runs D1 SQL through that Worker's fleet.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/d1sql"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const (
	codeD1NotFound      = 7404
	codeD1Exists        = 7502
	codeD1Error         = 7500
	codeR2BucketExists  = 10004
	codeR2BucketMissing = 10006
)

var (
	d1NameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	r2NameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
)

func registerStorage(mux *http.ServeMux, d *api.Deps, h *handlers) {
	acct := prefix + "/accounts/{account_id}"
	d1 := acct + "/d1/database"
	mux.HandleFunc("GET "+d1, d.Require(auth.D1Read, h.listD1))
	mux.HandleFunc("POST "+d1, d.Require(auth.D1Edit, h.createD1))
	mux.HandleFunc("GET "+d1+"/{database}", d.Require(auth.D1Read, h.getD1))
	mux.HandleFunc("DELETE "+d1+"/{database}", d.Require(auth.D1Edit, h.deleteD1))
	mux.HandleFunc("POST "+d1+"/{database}/query", d.Require(auth.D1Edit, h.queryD1))
	mux.HandleFunc("POST "+d1+"/{database}/raw", d.Require(auth.D1Edit, h.queryD1))
	registerD1Transfers(mux, d, h)

	r2 := acct + "/r2/buckets"
	mux.HandleFunc("GET "+r2, d.Require(auth.R2Read, h.listR2))
	mux.HandleFunc("POST "+r2, d.Require(auth.R2Edit, h.createR2))
	mux.HandleFunc("GET "+r2+"/{bucket}", d.Require(auth.R2Read, h.getR2))
	mux.HandleFunc("DELETE "+r2+"/{bucket}", d.Require(auth.R2Edit, h.deleteR2))
}

func d1View(db store.D1Database) map[string]any {
	return map[string]any{
		"uuid": db.UUID, "name": db.Name, "version": "production", "created_at": db.CreatedOn,
		"num_tables": 0, "file_size": 0, "running_in_region": "homeflare", "homeflare_worker": db.App, "homeflare_holder": db.Holder, "homeflare_pool": db.Pool,
	}
}

func (h *handlers) listD1(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	scope, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	name := r.URL.Query().Get("name")
	out := []map[string]any{}
	h.d.Store.View(func(st store.State) {
		for _, db := range st.D1 {
			if (name == "" || db.Name == name) && inScope(scope, db.Pool, st, db.App) {
				out = append(out, d1View(db))
			}
		}
	})
	api.List(w, out)
}

func (h *handlers) createD1(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	pool, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if !d1NameRe.MatchString(req.Name) {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "Database names are lowercase letters, digits, - and _")
		return
	}
	db := store.D1Database{UUID: newUUID(), Name: req.Name, Pool: scopePool(pool), CreatedOn: h.d.Now()}
	err := h.d.Store.Update(func(st *store.State) error {
		if st.FindD1(req.Name) != nil {
			return errExists
		}
		st.D1 = append(st.D1, db)
		return nil
	})
	if errors.Is(err, errExists) {
		api.Fail(w, http.StatusConflict, codeD1Exists, "A database with that name already exists")
		return
	}
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, d1View(db))
}

var errExists = errors.New("exists")

func (h *handlers) findD1(w http.ResponseWriter, r *http.Request) (store.D1Database, bool) {
	if !h.scriptAccountOK(w, r) {
		return store.D1Database{}, false
	}
	var db store.D1Database
	found := false
	h.d.Store.View(func(st store.State) {
		if p := st.FindD1(r.PathValue("database")); p != nil {
			db, found = *p, true
		}
	})
	if !found {
		api.Fail(w, http.StatusNotFound, codeD1NotFound, "The database "+r.PathValue("database")+" could not be found")
	}
	return db, found
}

func (h *handlers) getD1(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if db, ok := h.findD1(w, r); ok {
		api.OK(w, http.StatusOK, d1View(db))
	}
}

func (h *handlers) deleteD1(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	db, ok := h.findD1(w, r)
	if !ok {
		return
	}
	if app := h.boundBy("d1", db.UUID); db.Pool != "" && app != "" {
		api.Fail(w, http.StatusConflict, api.CodeConflict, "The pool's Worker "+app+" binds the database. Remove the binding and redeploy first.")
		return
	}
	if db.App != "" {
		api.Fail(w, http.StatusConflict, api.CodeConflict, "The database is bound to the Worker "+db.App+", which holds its data. Remove the binding and redeploy first.")
		return
	}
	if db.Holder != "" {
		holdMu.Lock()
		exists := false
		h.d.Store.View(func(st store.State) { exists = st.FindApp(db.Holder) != nil })
		var err error
		if exists {
			_, err = h.d.Deploy.Delete(r.Context(), db.Holder, true)
		}
		holdMu.Unlock()
		if err != nil {
			api.Fail(w, http.StatusInternalServerError, api.CodeInternal, "remove the holding Worker "+db.Holder+": "+err.Error())
			return
		}
	}
	_ = h.d.Store.Update(func(st *store.State) error {
		for i := range st.D1 {
			if st.D1[i].UUID == db.UUID {
				st.D1 = append(st.D1[:i], st.D1[i+1:]...)
				break
			}
		}
		return nil
	})
	api.OK(w, http.StatusOK, nil)
}

// queryD1 runs SQL through the owning Worker's fleet (celld d1 execute).
// Parameters are inlined as SQL literals (celld takes SQL only). celld
// returns the rows of every statement together, so one statement list gives
// one result entry; a {"batch": [...]} body gives one entry per query.
//
// /raw answers the same with each result as {columns, rows}.
func (h *handlers) queryD1(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	db, ok := h.findD1(w, r)
	if !ok {
		return
	}
	type query struct {
		SQL    string `json:"sql"`
		Params []any  `json:"params"`
	}
	var req struct {
		query
		Batch []query `json:"batch"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	queries := req.Batch
	if len(queries) == 0 {
		queries = []query{req.query}
	}
	var sqls []string
	for _, q := range queries {
		if strings.TrimSpace(q.SQL) == "" {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "No SQL to run")
			return
		}
		sql, err := d1sql.Bind(q.SQL, q.Params)
		if err != nil {
			api.Fail(w, http.StatusBadRequest, codeD1Error, err.Error())
			return
		}
		sqls = append(sqls, sql)
	}
	exec := func(sql string) ([]map[string]any, error) { return h.poolQuery(r.Context(), db, sql) }
	if db.Pool == "" {
		owner, err := h.d1Owner(r.Context(), db)
		if err != nil {
			api.Fail(w, http.StatusBadRequest, codeD1Error, err.Error())
			return
		}
		exec = func(sql string) ([]map[string]any, error) {
			return h.d.Deploy.D1Execute(r.Context(), owner, db.Name, sql)
		}
	}
	raw := strings.HasSuffix(r.URL.Path, "/raw")
	out := []map[string]any{}
	for _, sql := range sqls {
		start := time.Now()
		rows, err := exec(sql)
		if err != nil {
			api.Fail(w, http.StatusBadRequest, codeD1Error, err.Error())
			return
		}
		var results any = rows
		if raw {
			results = rawResults(rows)
		}
		out = append(out, map[string]any{
			"results": results, "success": true,
			"meta": map[string]any{
				"duration": float64(time.Since(start).Microseconds()) / 1000, "changes": 0, "last_row_id": 0, "changed_db": false,
				"size_after": 0, "rows_read": 0, "rows_written": 0,
			},
		})
	}
	api.OK(w, http.StatusOK, out)
}

// rawResults turns rows into D1's {columns, rows} form. celld returns each
// row's columns sorted by name, so that's the column order.
func rawResults(rows []map[string]any) map[string]any {
	cols := []string{}
	seen := map[string]bool{}
	for _, row := range rows {
		for k := range row {
			if !seen[k] {
				seen[k] = true
				cols = append(cols, k)
			}
		}
	}
	sort.Strings(cols)
	out := make([][]any, len(rows))
	for i, row := range rows {
		vals := make([]any, len(cols))
		for j, c := range cols {
			vals[j] = row[c]
		}
		out[i] = vals
	}
	return map[string]any{"columns": cols, "rows": out}
}

func r2View(b store.R2Bucket) map[string]any {
	return map[string]any{
		"name": b.Name, "creation_date": b.CreatedOn, "location": "homeflare",
		"storage_class": "Standard", "jurisdiction": "default", "homeflare_worker": b.App, "homeflare_pool": b.Pool,
	}
}

func (h *handlers) listR2(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	scope, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	h.d.Store.View(func(st store.State) {
		list := append([]store.R2Bucket(nil), st.R2...)
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		for _, b := range list {
			if inScope(scope, b.Pool, st, b.App) {
				out = append(out, r2View(b))
			}
		}
	})
	api.OK(w, http.StatusOK, map[string]any{"buckets": out})
}

func (h *handlers) createR2(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	pool, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if !r2NameRe.MatchString(req.Name) {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "Bucket names are 3-63 lowercase letters, digits and hyphens")
		return
	}
	b := store.R2Bucket{Name: req.Name, Pool: scopePool(pool), CreatedOn: h.d.Now()}
	err := h.d.Store.Update(func(st *store.State) error {
		if st.FindR2(req.Name) != nil {
			return errExists
		}
		st.R2 = append(st.R2, b)
		return nil
	})
	if errors.Is(err, errExists) {
		api.Fail(w, http.StatusConflict, codeR2BucketExists, "The bucket you tried to create already exists, and you own it.")
		return
	}
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, r2View(b))
}

func (h *handlers) findR2(w http.ResponseWriter, r *http.Request) (store.R2Bucket, bool) {
	if !h.scriptAccountOK(w, r) {
		return store.R2Bucket{}, false
	}
	var b store.R2Bucket
	found := false
	h.d.Store.View(func(st store.State) {
		if p := st.FindR2(r.PathValue("bucket")); p != nil {
			b, found = *p, true
		}
	})
	if !found {
		api.Fail(w, http.StatusNotFound, codeR2BucketMissing, "The specified bucket does not exist.")
	}
	return b, found
}

func (h *handlers) getR2(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if b, ok := h.findR2(w, r); ok {
		api.OK(w, http.StatusOK, r2View(b))
	}
}

func (h *handlers) deleteR2(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	b, ok := h.findR2(w, r)
	if !ok {
		return
	}
	if app := h.boundBy("r2_bucket", b.Name); b.Pool != "" && app != "" {
		api.Fail(w, http.StatusConflict, api.CodeConflict, "The pool's Worker "+app+" binds the bucket. Remove the binding and redeploy first.")
		return
	}
	if b.App != "" {
		api.Fail(w, http.StatusConflict, api.CodeConflict, "The bucket is bound to the Worker "+b.App+", which holds its objects. Remove the binding and redeploy first.")
		return
	}
	_ = h.d.Store.Update(func(st *store.State) error {
		for i := range st.R2 {
			if st.R2[i].Name == b.Name {
				st.R2 = append(st.R2[:i], st.R2[i+1:]...)
				break
			}
		}
		return nil
	})
	api.OK(w, http.StatusOK, nil)
}

// newUUID returns a random UUID (v4 layout), as D1 ids are.
func newUUID() string {
	h := auth.NewID() // 32 random hex characters
	b := []byte(h)
	b[12] = '4'
	b[16] = "89ab"[int(b[16])%4]
	return string(b[:8]) + "-" + string(b[8:12]) + "-" + string(b[12:16]) + "-" + string(b[16:20]) + "-" + string(b[20:])
}

// poolQuery runs SQL on a pool's database through the pool's admin Worker,
// starting the pool when it isn't running (a database made before any
// Worker of the pool was deployed).
func (h *handlers) poolQuery(ctx context.Context, db store.D1Database, sql string) ([]map[string]any, error) {
	if h.d.Pools == nil {
		return nil, errors.New("this platform can't run workerd pools")
	}
	rows, err := h.d.Pools.Query(ctx, db.Pool, db.UUID, sql)
	if err == nil || !strings.Contains(err.Error(), "admin Worker") {
		return rows, err
	}
	if err := h.d.Pools.EnsurePool(ctx, db.Pool); err != nil {
		return nil, fmt.Errorf("start the pool %q: %w", db.Pool, err)
	}
	return h.d.Pools.Query(ctx, db.Pool, db.UUID, sql)
}

// boundBy names a Worker whose current bindings include the resource
// (typ d1, r2_bucket or kv_namespace; id its UUID, name or id), or "".
// A pool's resources outlive its Workers, so deleting one checks them all.
func (h *handlers) boundBy(typ, id string) string {
	key := map[string]string{"d1": "id", "r2_bucket": "bucket_name", "kv_namespace": "namespace_id"}[typ]
	found := ""
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			for _, b := range a.Bindings {
				if t, _ := b["type"].(string); t == typ {
					if v, _ := b[key].(string); v == id && !a.Archived {
						found = a.Name
						return
					}
				}
			}
		}
	})
	return found
}
