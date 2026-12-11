package cloudflare

// D1 imports and exports, the way Wrangler drives them:
//
//	wrangler d1 execute DB --remote --file dump.sql
//	  POST .../import {"action":"init","etag":md5}   -> {upload_url, filename}
//	  PUT  <upload_url> (the file)                   -> ETag: md5
//	  POST .../import {"action":"ingest",...}        -> {status: "complete", result}
//	wrangler d1 export DB --remote --output dump.sql
//	  POST .../export {"output_format":"polling",...} -> {status: "complete", result: {signed_url}}
//	  GET  <signed_url>
//
// The upload and download URLs carry a random token instead of
// credentials, like Cloudflare's presigned URLs, and expire after an hour.

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/d1sql"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const (
	transferTTL   = time.Hour
	maxImportSize = 5 << 30 // D1's own import limit
	exportPage    = 1000
)

type transfer struct {
	db      string // database uuid
	path    string
	etag    string // md5 of the uploaded file, once it's there
	export  bool
	expires time.Time
}

type transfers struct {
	mu  sync.Mutex
	all map[string]*transfer // by token
}

var d1Transfers = &transfers{all: map[string]*transfer{}}

func (t *transfers) add(tr *transfer) string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	for k, x := range t.all {
		if now.After(x.expires) {
			os.Remove(x.path)
			delete(t.all, k)
		}
	}
	t.all[token] = tr
	return token
}

func (t *transfers) get(token string) (*transfer, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr, ok := t.all[token]
	if !ok || time.Now().After(tr.expires) {
		return nil, false
	}
	return tr, true
}

func registerD1Transfers(mux *http.ServeMux, d *api.Deps, h *handlers) {
	db := prefix + "/accounts/{account_id}/d1/database/{database}"
	mux.HandleFunc("POST "+db+"/import", d.Require(auth.D1Edit, h.importD1))
	mux.HandleFunc("POST "+db+"/export", d.Require(auth.D1Read, h.exportD1))
	mux.HandleFunc("PUT /homeflare/v1/d1-transfer/{token}", h.uploadD1)
	mux.HandleFunc("GET /homeflare/v1/d1-transfer/{token}", h.downloadD1)
}

func (h *handlers) transferDir() (string, error) {
	dir := filepath.Join(h.d.Config.DataDir, "d1-transfers")
	return dir, os.MkdirAll(dir, 0o700)
}

// transferURL is the token URL on the host the client used.
func transferURL(r *http.Request, token string) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/homeflare/v1/d1-transfer/" + token
}

// boundD1 finds the database and the Worker whose fleet holds it, which is
// a holding Worker while no Worker binds it (db.App is set to that Worker).
func (h *handlers) boundD1(w http.ResponseWriter, r *http.Request) (store.D1Database, bool) {
	db, ok := h.findD1(w, r)
	if !ok || db.Pool != "" {
		return db, ok
	}
	owner, err := h.d1Owner(r.Context(), db)
	if err != nil {
		api.Fail(w, http.StatusBadRequest, codeD1Error, err.Error())
		return db, false
	}
	db.App = owner
	return db, true
}

func (h *handlers) importD1(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	db, ok := h.boundD1(w, r)
	if !ok {
		return
	}
	var req struct {
		Action   string `json:"action"`
		ETag     string `json:"etag"`
		Filename string `json:"filename"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	switch req.Action {
	case "init":
		dir, err := h.transferDir()
		if err != nil {
			api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
			return
		}
		tr := &transfer{db: db.UUID, expires: time.Now().Add(transferTTL)}
		token := d1Transfers.add(tr)
		tr.path = filepath.Join(dir, token+".sql")
		api.OK(w, http.StatusOK, map[string]any{
			"success": true, "filename": token, "upload_url": transferURL(r, token),
		})
	case "ingest":
		tr, ok := d1Transfers.get(req.Filename)
		if !ok || tr.export || tr.db != db.UUID || tr.etag == "" {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "No uploaded file with that name; upload it first")
			return
		}
		if req.ETag != "" && req.ETag != tr.etag {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "The uploaded file doesn't match its etag")
			return
		}
		sql, _ := os.ReadFile(tr.path)
		start := time.Now()
		var err error
		if db.Pool != "" {
			_, err = h.poolQuery(r.Context(), db, string(sql))
		} else {
			_, err = h.d.Deploy.D1ExecuteFile(r.Context(), db.App, db.Name, tr.path)
		}
		os.Remove(tr.path)
		if err != nil {
			api.OK(w, http.StatusOK, map[string]any{
				"success": true, "status": "error", "error": err.Error(), "errors": []string{err.Error()}, "messages": []string{},
			})
			return
		}
		api.OK(w, http.StatusOK, map[string]any{
			"success": true, "status": "complete", "messages": []string{},
			"result": map[string]any{
				"num_queries": d1sql.Statements(string(sql)), "final_bookmark": "",
				"meta": map[string]any{"duration": float64(time.Since(start).Microseconds()) / 1000, "rows_read": 0, "rows_written": 0, "size_after": 0},
			},
		})
	case "poll":
		// Ingest finishes before it answers, so there's never anything to wait for.
		api.OK(w, http.StatusOK, map[string]any{"success": true, "status": "complete", "messages": []string{},
			"result": map[string]any{"num_queries": 0, "final_bookmark": "", "meta": map[string]any{"duration": 0, "rows_read": 0, "rows_written": 0, "size_after": 0}}})
	default:
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "action must be init, ingest or poll")
	}
}

func (h *handlers) uploadD1(w http.ResponseWriter, r *http.Request) {
	tr, ok := d1Transfers.get(r.PathValue("token"))
	if !ok || tr.export {
		http.Error(w, "unknown or expired upload URL", http.StatusNotFound)
		return
	}
	f, err := os.OpenFile(tr.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sum := md5.New()
	_, err = io.Copy(io.MultiWriter(f, sum), http.MaxBytesReader(w, r.Body, maxImportSize))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tr.path)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tr.etag = hex.EncodeToString(sum.Sum(nil))
	w.Header().Set("ETag", `"`+tr.etag+`"`)
	w.WriteHeader(http.StatusOK)
}

func (h *handlers) downloadD1(w http.ResponseWriter, r *http.Request) {
	tr, ok := d1Transfers.get(r.PathValue("token"))
	if !ok || !tr.export {
		http.Error(w, "unknown or expired download URL", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/sql")
	w.Header().Set("Content-Disposition", `attachment; filename="export.sql"`)
	http.ServeFile(w, r, tr.path)
}

// exportD1 writes the database as SQL: the schema from sqlite_master, then
// INSERTs for every row, read a page at a time.
func (h *handlers) exportD1(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	db, ok := h.boundD1(w, r)
	if !ok {
		return
	}
	var req struct {
		DumpOptions struct {
			NoSchema bool     `json:"no_schema"`
			NoData   bool     `json:"no_data"`
			Tables   []string `json:"tables"`
		} `json:"dump_options"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	dir, err := h.transferDir()
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	tr := &transfer{db: db.UUID, export: true, expires: time.Now().Add(transferTTL)}
	token := d1Transfers.add(tr)
	tr.path = filepath.Join(dir, token+".sql")
	f, err := os.OpenFile(tr.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	query := func(sql string) ([]map[string]any, error) {
		if db.Pool != "" {
			return h.poolQuery(r.Context(), db, sql)
		}
		return h.d.Deploy.D1Execute(r.Context(), db.App, db.Name, sql)
	}
	err = writeDump(f, query, req.DumpOptions.Tables, !req.DumpOptions.NoSchema, !req.DumpOptions.NoData)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tr.path)
		api.OK(w, http.StatusOK, map[string]any{"success": true, "status": "error", "error": err.Error(), "messages": []string{}})
		return
	}
	api.OK(w, http.StatusOK, map[string]any{
		"success": true, "status": "complete", "messages": []string{},
		"result": map[string]any{"filename": db.Name + ".sql", "signed_url": transferURL(r, token)},
	})
}

// internalTable reports tables that belong to SQLite, D1 or celld.
func internalTable(name string) bool {
	return strings.HasPrefix(name, "sqlite_") || strings.HasPrefix(name, "_cf_") || strings.HasPrefix(name, "_litestream_")
}

func writeDump(w io.Writer, query func(string) ([]map[string]any, error), only []string, schema, data bool) error {
	objects, err := query("SELECT type, name, tbl_name, sql FROM sqlite_master WHERE sql IS NOT NULL")
	if err != nil {
		return err
	}
	wanted := func(table string) bool {
		if internalTable(table) {
			return false
		}
		if len(only) == 0 {
			return true
		}
		for _, t := range only {
			if t == table {
				return true
			}
		}
		return false
	}
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	order := map[string]int{"table": 0, "index": 1, "view": 2, "trigger": 3}
	sort.SliceStable(objects, func(i, j int) bool { return order[str(objects[i], "type")] < order[str(objects[j], "type")] })

	if _, err := fmt.Fprintln(w, "PRAGMA defer_foreign_keys=TRUE;"); err != nil {
		return err
	}
	var tables []string
	for _, o := range objects {
		if !wanted(str(o, "tbl_name")) {
			continue
		}
		if str(o, "type") == "table" {
			tables = append(tables, str(o, "name"))
		}
		if schema {
			if _, err := fmt.Fprintf(w, "%s;\n", str(o, "sql")); err != nil {
				return err
			}
		}
	}
	if !data {
		return nil
	}
	for _, t := range tables {
		cols, err := query("PRAGMA table_info(" + d1sql.Ident(t) + ")")
		if err != nil {
			return err
		}
		cid := func(c map[string]any) int64 { num, _ := c["cid"].(json.Number); n, _ := num.Int64(); return n }
		sort.Slice(cols, func(i, j int) bool { return cid(cols[i]) < cid(cols[j]) })
		var names, quoted []string
		for _, c := range cols {
			names = append(names, str(c, "name"))
			quoted = append(quoted, d1sql.Ident(str(c, "name")))
		}
		head := "INSERT INTO " + d1sql.Ident(t) + " (" + strings.Join(quoted, ",") + ") VALUES("
		for offset := 0; ; offset += exportPage {
			rows, err := query(fmt.Sprintf("SELECT * FROM %s ORDER BY rowid LIMIT %d OFFSET %d", d1sql.Ident(t), exportPage, offset))
			if err != nil && offset == 0 && strings.Contains(err.Error(), "rowid") {
				rows, err = query(fmt.Sprintf("SELECT * FROM %s LIMIT %d OFFSET %d", d1sql.Ident(t), exportPage, offset)) // WITHOUT ROWID
			}
			if err != nil {
				return err
			}
			for _, row := range rows {
				vals := make([]string, len(names))
				for i, n := range names {
					v := row[n]
					if num, ok := v.(json.Number); ok {
						v = num
					}
					lit, err := d1sql.Literal(v)
					if err != nil {
						return fmt.Errorf("table %s: %w", t, err)
					}
					vals[i] = lit
				}
				if _, err := fmt.Fprintf(w, "%s%s);\n", head, strings.Join(vals, ",")); err != nil {
					return err
				}
			}
			if len(rows) < exportPage {
				break
			}
		}
	}
	return nil
}
