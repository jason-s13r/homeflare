package cloudflare

// KV namespaces: Cloudflare's /storage/kv/namespaces API, which `wrangler
// kv namespace|key|bulk --remote` and Wrangler's automatic provisioning use.
// On celld a namespace is a cell in the fleet of the Worker that binds it,
// so values can be read and written once that Worker is deployed.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const (
	codeKVNotFound = 10013
	codeKVKeyGone  = 10009
	maxKVValue     = 25 << 20
)

func registerKV(mux *http.ServeMux, d *api.Deps, h *handlers) {
	ns := prefix + "/accounts/{account_id}/storage/kv/namespaces"
	read := func(f api.Handler) http.HandlerFunc { return d.Require(auth.KVRead, f) }
	edit := func(f api.Handler) http.HandlerFunc { return d.Require(auth.KVEdit, f) }
	mux.HandleFunc("GET "+ns, read(h.listKV))
	mux.HandleFunc("POST "+ns, edit(h.createKV))
	mux.HandleFunc("GET "+ns+"/{ns}", read(h.getKV))
	mux.HandleFunc("PUT "+ns+"/{ns}", edit(h.renameKV))
	mux.HandleFunc("DELETE "+ns+"/{ns}", edit(h.deleteKV))
	mux.HandleFunc("GET "+ns+"/{ns}/keys", read(h.listKVKeys))
	mux.HandleFunc("GET "+ns+"/{ns}/values/{key...}", read(h.getKVValue))
	mux.HandleFunc("PUT "+ns+"/{ns}/values/{key...}", edit(h.putKVValue))
	mux.HandleFunc("DELETE "+ns+"/{ns}/values/{key...}", edit(h.deleteKVValue))
	mux.HandleFunc("GET "+ns+"/{ns}/metadata/{key...}", read(h.getKVMetadata))
	mux.HandleFunc("PUT "+ns+"/{ns}/bulk", edit(h.putKVBulk))
	mux.HandleFunc("DELETE "+ns+"/{ns}/bulk", edit(h.deleteKVBulk))
	mux.HandleFunc("POST "+ns+"/{ns}/bulk/delete", edit(h.deleteKVBulk))
	mux.HandleFunc("POST "+ns+"/{ns}/bulk/get", read(h.getKVBulk))
}

func kvView(n store.KVNamespace) map[string]any {
	return map[string]any{"id": n.ID, "title": n.Title, "supports_url_encoding": true, "homeflare_worker": n.App, "homeflare_pool": n.Pool}
}

func (h *handlers) listKV(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	scope, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	var list []store.KVNamespace
	h.d.Store.View(func(st store.State) {
		for _, n := range st.KV {
			if inScope(scope, n.Pool, st, n.App) {
				list = append(list, n)
			}
		}
	})
	sort.Slice(list, func(i, j int) bool { return list[i].Title < list[j].Title })
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	if page < 1 {
		page = 1
	}
	if perPage < 1 || perPage > 1000 {
		perPage = 20
	}
	out := []map[string]any{}
	for i := (page - 1) * perPage; i < len(list) && i < page*perPage; i++ {
		out = append(out, kvView(list[i]))
	}
	api.OK(w, http.StatusOK, out)
}

func (h *handlers) createKV(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	pool, ok := h.requestPool(w, r)
	if !ok {
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" || len(req.Title) > 512 {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "A namespace needs a title of at most 512 characters")
		return
	}
	n := store.KVNamespace{ID: strings.ReplaceAll(newUUID(), "-", ""), Title: req.Title, Pool: scopePool(pool), CreatedOn: h.d.Now()}
	err := h.d.Store.Update(func(st *store.State) error {
		for _, x := range st.KV {
			if x.Title == req.Title {
				return errExists
			}
		}
		st.KV = append(st.KV, n)
		return nil
	})
	if errors.Is(err, errExists) {
		api.Fail(w, http.StatusConflict, 10014, "A namespace with this account ID and title already exists")
		return
	} else if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, kvView(n))
}

func (h *handlers) findKV(w http.ResponseWriter, r *http.Request) (store.KVNamespace, bool) {
	if !h.scriptAccountOK(w, r) {
		return store.KVNamespace{}, false
	}
	var n store.KVNamespace
	found := false
	h.d.Store.View(func(st store.State) {
		if x := st.FindKV(r.PathValue("ns")); x != nil {
			n, found = *x, true
		}
	})
	if !found {
		api.Fail(w, http.StatusNotFound, codeKVNotFound, "namespace not found")
	}
	return n, found
}

func (h *handlers) getKV(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if n, ok := h.findKV(w, r); ok {
		api.OK(w, http.StatusOK, kvView(n))
	}
}

func (h *handlers) renameKV(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, ok := h.findKV(w, r)
	if !ok {
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	_ = h.d.Store.Update(func(st *store.State) error {
		if x := st.FindKV(n.ID); x != nil {
			x.Title = req.Title
			n = *x
		}
		return nil
	})
	api.OK(w, http.StatusOK, kvView(n))
}

func (h *handlers) deleteKV(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, ok := h.findKV(w, r)
	if !ok {
		return
	}
	if app := h.boundBy("kv_namespace", n.ID); n.Pool != "" && app != "" {
		api.Fail(w, http.StatusConflict, api.CodeConflict, "The pool's Worker "+app+" binds the namespace. Remove the binding and redeploy first.")
		return
	}
	if n.App != "" {
		api.Fail(w, http.StatusConflict, api.CodeConflict, "The namespace is bound to the Worker "+n.App+", which holds its values. Remove the binding and redeploy first.")
		return
	}
	_ = h.d.Store.Update(func(st *store.State) error {
		for i := range st.KV {
			if st.KV[i].ID == n.ID {
				st.KV = append(st.KV[:i], st.KV[i+1:]...)
				break
			}
		}
		return nil
	})
	api.OK(w, http.StatusOK, nil)
}

// kvTarget finds the namespace, its Worker and the runtime's KV access.
func (h *handlers) kvTarget(w http.ResponseWriter, r *http.Request) (store.KVNamespace, runtime.KV, bool) {
	n, ok := h.findKV(w, r)
	if !ok {
		return n, nil, false
	}
	// A pool's namespace, through the pool's admin Worker (see objectBucket).
	if n.Pool != "" && h.d.Pools != nil {
		n.App = n.Pool
		return n, h.d.Pools.KV(), true
	}
	kv, ok := h.d.Runtime.(runtime.KV)
	if !ok {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "this runtime doesn't expose KV")
		return n, nil, false
	}
	if n.App == "" {
		api.Fail(w, http.StatusConflict, api.CodeConflict,
			"No Worker binds the namespace "+n.Title+" yet. On Homeflare a namespace lives with the Worker that binds it: add the kv_namespaces binding and deploy first.")
		return n, nil, false
	}
	return n, kv, true
}

func kvFail(w http.ResponseWriter, err error) {
	if errors.Is(err, runtime.ErrNotFound) {
		api.Fail(w, http.StatusNotFound, codeKVKeyGone, "get: 'key not found'")
		return
	}
	api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
}

func (h *handlers) listKVKeys(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, kv, ok := h.kvTarget(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	keys, cursor, err := kv.KVList(r.Context(), n.App, n.ID, q.Get("prefix"), q.Get("cursor"), limit)
	if err != nil {
		kvFail(w, err)
		return
	}
	api.OKWithInfo(w, keys, map[string]any{"count": len(keys), "cursor": cursor})
}

func (h *handlers) getKVValue(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, kv, ok := h.kvTarget(w, r)
	if !ok {
		return
	}
	var buf bytes.Buffer
	if err := kv.KVGet(r.Context(), n.App, n.ID, r.PathValue("key"), &buf); err != nil {
		kvFail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	_, _ = w.Write(buf.Bytes())
}

// kvKey finds one key's listing entry (expiration and metadata).
func kvKey(r *http.Request, kv runtime.KV, n store.KVNamespace, key string) (runtime.KVKey, bool, error) {
	keys, _, err := kv.KVList(r.Context(), n.App, n.ID, key, "", 1000)
	if err != nil {
		return runtime.KVKey{}, false, err
	}
	for _, k := range keys {
		if k.Name == key {
			return k, true, nil
		}
	}
	return runtime.KVKey{}, false, nil
}

func (h *handlers) getKVMetadata(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, kv, ok := h.kvTarget(w, r)
	if !ok {
		return
	}
	k, found, err := kvKey(r, kv, n, r.PathValue("key"))
	if err != nil {
		kvFail(w, err)
		return
	}
	if !found {
		api.Fail(w, http.StatusNotFound, codeKVKeyGone, "metadata: 'key not found'")
		return
	}
	var meta any
	_ = json.Unmarshal(k.Metadata, &meta)
	api.OK(w, http.StatusOK, meta)
}

// putKVValue takes the value as the raw body, or as multipart form fields
// value and metadata (what Wrangler sends when there's metadata).
func (h *handlers) putKVValue(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, kv, ok := h.kvTarget(w, r)
	if !ok {
		return
	}
	put := runtime.KVPut{Key: r.PathValue("key")}
	q := r.URL.Query()
	put.Expiration, _ = strconv.ParseInt(q.Get("expiration"), 10, 64)
	put.ExpirationTTL, _ = strconv.ParseInt(q.Get("expiration_ttl"), 10, 64)
	var value []byte
	var err error
	if mt, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "multipart/form-data" {
		mr := multipart.NewReader(http.MaxBytesReader(w, r.Body, maxKVValue+64<<10), params["boundary"])
		for {
			part, perr := mr.NextPart()
			if perr == io.EOF {
				break
			} else if perr != nil {
				err = perr
				break
			}
			b, _ := io.ReadAll(io.LimitReader(part, maxKVValue+1))
			switch part.FormName() {
			case "value":
				value = b
			case "metadata":
				if json.Valid(b) {
					put.Metadata = b
				}
			}
		}
	} else {
		value, err = io.ReadAll(http.MaxBytesReader(w, r.Body, maxKVValue))
	}
	if err != nil {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, err.Error())
		return
	}
	put.Value, put.Base64 = base64.StdEncoding.EncodeToString(value), true
	if err := kv.KVPut(r.Context(), n.App, n.ID, []runtime.KVPut{put}); err != nil {
		kvFail(w, err)
		return
	}
	api.OK(w, http.StatusOK, map[string]any{})
}

func (h *handlers) deleteKVValue(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, kv, ok := h.kvTarget(w, r)
	if !ok {
		return
	}
	if err := kv.KVDelete(r.Context(), n.App, n.ID, r.PathValue("key")); err != nil {
		kvFail(w, err)
		return
	}
	api.OK(w, http.StatusOK, map[string]any{})
}

func (h *handlers) putKVBulk(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, kv, ok := h.kvTarget(w, r)
	if !ok {
		return
	}
	var puts []runtime.KVPut
	if !api.DecodeJSON(w, r, &puts) {
		return
	}
	if err := kv.KVPut(r.Context(), n.App, n.ID, puts); err != nil {
		kvFail(w, err)
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"successful_key_count": len(puts), "unsuccessful_keys": []string{}})
}

func (h *handlers) deleteKVBulk(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, kv, ok := h.kvTarget(w, r)
	if !ok {
		return
	}
	var keys []string
	if !api.DecodeJSON(w, r, &keys) {
		return
	}
	if err := kv.KVDelete(r.Context(), n.App, n.ID, keys...); err != nil {
		kvFail(w, err)
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"successful_key_count": len(keys), "unsuccessful_keys": []string{}})
}

func (h *handlers) getKVBulk(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	n, kv, ok := h.kvTarget(w, r)
	if !ok {
		return
	}
	var req struct {
		Keys         []string `json:"keys"`
		Type         string   `json:"type"`
		WithMetadata bool     `json:"withMetadata"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Keys) > 100 {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "At most 100 keys per bulk get")
		return
	}
	out := map[string]any{}
	for _, key := range req.Keys {
		var buf bytes.Buffer
		err := kv.KVGet(r.Context(), n.App, n.ID, key, &buf)
		if errors.Is(err, runtime.ErrNotFound) {
			out[key] = nil
			continue
		} else if err != nil {
			kvFail(w, err)
			return
		}
		var value any = buf.String()
		if req.Type == "json" {
			var j any
			if json.Unmarshal(buf.Bytes(), &j) == nil {
				value = j
			}
		}
		if !req.WithMetadata {
			out[key] = value
			continue
		}
		k, _, err := kvKey(r, kv, n, key)
		if err != nil {
			kvFail(w, err)
			return
		}
		var meta any
		_ = json.Unmarshal(k.Metadata, &meta)
		out[key] = map[string]any{"value": value, "metadata": meta, "expiration": k.Expiration}
	}
	api.OK(w, http.StatusOK, map[string]any{"values": out})
}
