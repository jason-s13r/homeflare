package cloudflare

// R2 objects (Cloudflare's /r2/buckets/{bucket}/objects API, which `wrangler
// r2 object get|put|delete --remote` and the Dashboard use) and Durable
// Object namespaces. Both read the owning Worker's fleet through the runtime.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const (
	codeR2ObjectMissing = 10007
	maxObjectUpload     = 300 << 20 // Wrangler's own limit
	maxDelimitedScan    = 20000
)

func registerObjects(mux *http.ServeMux, d *api.Deps, h *handlers) {
	objects := prefix + "/accounts/{account_id}/r2/buckets/{bucket}/objects"
	mux.HandleFunc("GET "+objects, d.Require(auth.R2Read, h.listObjects))
	mux.HandleFunc("GET "+objects+"/{key...}", d.Require(auth.R2Read, h.getObject))
	mux.HandleFunc("HEAD "+objects+"/{key...}", d.Require(auth.R2Read, h.getObject))
	mux.HandleFunc("PUT "+objects+"/{key...}", d.Require(auth.R2Edit, h.putObject))
	mux.HandleFunc("DELETE "+objects+"/{key...}", d.Require(auth.R2Edit, h.deleteObject))

	ns := prefix + "/accounts/{account_id}/workers/durable_objects/namespaces"
	mux.HandleFunc("GET "+ns, d.Require(auth.WorkersScriptsRead, h.listNamespaces))
	mux.HandleFunc("GET "+ns+"/{id}/objects", d.Require(auth.WorkersScriptsRead, h.listNamespaceObjects))
}

func (h *handlers) storage(w http.ResponseWriter) (runtime.Storage, bool) {
	s, ok := h.d.Runtime.(runtime.Storage)
	if !ok {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, "this runtime doesn't expose its storage")
	}
	return s, ok
}

// objectBucket finds the bucket and its owning Worker. A bucket no Worker
// binds yet has nowhere to keep objects.
func (h *handlers) objectBucket(w http.ResponseWriter, r *http.Request, writing bool) (store.R2Bucket, runtime.Storage, bool) {
	b, ok := h.findR2(w, r)
	if !ok {
		return b, nil, false
	}
	// A pool's bucket: its objects are the pool's, reached through the
	// pool's admin Worker, which takes the pool where a runtime takes the
	// app.
	if b.Pool != "" && h.d.Pools != nil {
		b.App = b.Pool
		return b, h.d.Pools.Storage(), true
	}
	s, ok := h.storage(w)
	if !ok {
		return b, nil, false
	}
	if b.App == "" && writing {
		api.Fail(w, http.StatusConflict, api.CodeConflict,
			"No Worker binds "+b.Name+" yet. On Homeflare a bucket's objects live with the Worker that binds it: add the r2_buckets binding and deploy first.")
		return b, nil, false
	}
	return b, s, true
}

func objectView(o runtime.R2Object) map[string]any {
	http := o.HTTPMetadata
	if http == nil {
		http = map[string]string{}
	}
	custom := o.Custom
	if custom == nil {
		custom = map[string]string{}
	}
	return map[string]any{
		"key": o.Key, "size": o.Size, "etag": o.ETag, "storage_class": "Standard",
		"last_modified":   time.UnixMilli(o.Uploaded).UTC().Format(time.RFC3339Nano),
		"http_metadata":   http,
		"custom_metadata": custom,
	}
}

// listObjects: ?prefix=&delimiter=/&cursor=&per_page= (Cloudflare's names).
func (h *handlers) listObjects(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	b, s, ok := h.objectBucket(w, r, false)
	if !ok {
		return
	}
	q := r.URL.Query()
	prefix, delimiter, cursor := q.Get("prefix"), q.Get("delimiter"), q.Get("cursor")
	if cursor == "" {
		cursor = q.Get("start_after")
	}
	perPage, _ := strconv.Atoi(q.Get("per_page"))
	if perPage <= 0 || perPage > 1000 {
		perPage = 1000
	}
	objects := []map[string]any{}
	info := map[string]any{"cursor": "", "is_truncated": false, "per_page": perPage, "delimited": []string{}}
	if b.App == "" {
		writeObjectList(w, objects, info)
		return
	}
	if delimiter == "" {
		objs, next, err := s.R2List(r.Context(), b.App, b.Name, prefix, cursor, perPage)
		if err != nil {
			api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
			return
		}
		for _, o := range objs {
			objects = append(objects, objectView(o))
		}
		info["cursor"], info["is_truncated"] = next, next != ""
		writeObjectList(w, objects, info)
		return
	}

	// celld lists flat, so group by the delimiter here (one level, like a folder).
	var delimited []string
	seen := map[string]bool{}
	after, scanned := cursor, 0
	for {
		objs, next, err := s.R2List(r.Context(), b.App, b.Name, prefix, after, 1000)
		if err != nil {
			api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
			return
		}
		for _, o := range objs {
			rest := strings.TrimPrefix(o.Key, prefix)
			if i := strings.Index(rest, delimiter); i >= 0 {
				p := prefix + rest[:i+len(delimiter)]
				if !seen[p] {
					seen[p] = true
					delimited = append(delimited, p)
				}
				continue
			}
			objects = append(objects, objectView(o))
		}
		scanned += len(objs)
		if next == "" || scanned >= maxDelimitedScan {
			info["is_truncated"] = next != ""
			info["cursor"] = next
			break
		}
		after = next
	}
	sort.Strings(delimited)
	info["delimited"] = delimited
	writeObjectList(w, objects, info)
}

func writeObjectList(w http.ResponseWriter, objects []map[string]any, info map[string]any) {
	api.OKWithInfo(w, objects, info)
}

// getObject returns the object's bytes with its HTTP metadata as headers.
// ?download=1 asks the browser to save it.
func (h *handlers) getObject(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	b, s, ok := h.objectBucket(w, r, false)
	if !ok {
		return
	}
	key := r.PathValue("key")
	if b.App == "" {
		api.Fail(w, http.StatusNotFound, codeR2ObjectMissing, "The specified key does not exist.")
		return
	}
	o, err := s.R2Head(r.Context(), b.App, b.Name, key)
	if errors.Is(err, runtime.ErrNotFound) {
		api.Fail(w, http.StatusNotFound, codeR2ObjectMissing, "The specified key does not exist.")
		return
	} else if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	hdr := w.Header()
	ct := o.HTTPMetadata["contentType"]
	if ct == "" {
		ct = mime.TypeByExtension(path.Ext(key))
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	hdr.Set("Content-Type", ct)
	for k, name := range map[string]string{
		"contentLanguage": "Content-Language", "contentDisposition": "Content-Disposition",
		"contentEncoding": "Content-Encoding", "cacheControl": "Cache-Control",
	} {
		if v := o.HTTPMetadata[k]; v != "" {
			hdr.Set(name, v)
		}
	}
	if r.URL.Query().Get("download") != "" {
		hdr.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(key)}))
	}
	// Don't let a stored HTML or SVG object run as the Dashboard's origin.
	hdr.Set("Content-Security-Policy", "sandbox")
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("ETag", `"`+o.ETag+`"`)
	hdr.Set("Last-Modified", time.UnixMilli(o.Uploaded).UTC().Format(http.TimeFormat))
	hdr.Set("Content-Length", strconv.FormatInt(o.Size, 10))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	if err := s.R2Get(r.Context(), b.App, b.Name, key, w); err != nil {
		h.d.Log.Warn("r2 get", "bucket", b.Name, "key", key, "err", err)
	}
}

func (h *handlers) putObject(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	b, s, ok := h.objectBucket(w, r, true)
	if !ok {
		return
	}
	key := r.PathValue("key")
	if key == "" || len(key) > 1024 {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "Object keys are 1-1024 bytes")
		return
	}
	opts := runtime.R2Put{
		ContentType: r.Header.Get("Content-Type"), ContentLanguage: r.Header.Get("Content-Language"),
		ContentDisposition: r.Header.Get("Content-Disposition"), ContentEncoding: r.Header.Get("Content-Encoding"),
		CacheControl: r.Header.Get("Cache-Control"), Size: max(r.ContentLength, 0),
	}
	// Custom metadata as S3 sends it (x-amz-meta-<name>), which Homeflare's
	// tools use to copy objects whole.
	for k, v := range r.Header {
		if name, ok := strings.CutPrefix(strings.ToLower(k), "x-amz-meta-"); ok && name != "" && len(v) > 0 {
			if opts.Custom == nil {
				opts.Custom = map[string]string{}
			}
			opts.Custom[name] = v[0]
		}
	}
	body := http.MaxBytesReader(w, r.Body, maxObjectUpload)
	if err := s.R2Put(r.Context(), b.App, b.Name, key, body, opts); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			api.Fail(w, http.StatusRequestEntityTooLarge, api.CodeInvalidRequest, "Objects uploaded through the API are at most 300 MiB")
			return
		}
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	_, _ = io.Copy(io.Discard, body)
	o, err := s.R2Head(r.Context(), b.App, b.Name, key)
	if err != nil {
		api.OK(w, http.StatusOK, map[string]any{"key": key})
		return
	}
	api.OK(w, http.StatusOK, objectView(o))
}

func (h *handlers) deleteObject(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	b, s, ok := h.objectBucket(w, r, true)
	if !ok {
		return
	}
	if err := s.R2Delete(r.Context(), b.App, b.Name, r.PathValue("key")); err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, map[string]any{})
}

// Durable Object namespaces: one per (Worker, class).

func namespaceID(app, class string) string {
	sum := sha256.Sum256([]byte("homeflare-do:" + app + ":" + class))
	return hex.EncodeToString(sum[:16])
}

type namespace struct{ App, Class string }

// doClasses lists the classes a Worker declares, from its migrations and
// bindings (set by wrangler deploy).
func doClasses(a store.App) []string {
	seen := map[string]bool{}
	var out []string
	add := func(c string) {
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, m := range a.Migrations {
		for _, k := range []string{"new_classes", "new_sqlite_classes"} {
			if list, ok := m[k].([]any); ok {
				for _, c := range list {
					s, _ := c.(string)
					add(s)
				}
			}
		}
		if list, ok := m["renamed_classes"].([]any); ok {
			for _, x := range list {
				if rc, ok := x.(map[string]any); ok {
					to, _ := rc["to"].(string)
					add(to)
				}
			}
		}
		if list, ok := m["deleted_classes"].([]any); ok {
			for _, c := range list {
				s, _ := c.(string)
				delete(seen, s)
				out = remove(out, s)
			}
		}
	}
	for _, bnd := range a.Bindings {
		if bnd["type"] == "durable_object_namespace" {
			if sn, _ := bnd["script_name"].(string); sn == "" || sn == a.Name {
				c, _ := bnd["class_name"].(string)
				add(c)
			}
		}
	}
	return out
}

func remove(list []string, s string) []string {
	out := list[:0]
	for _, x := range list {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}

func (h *handlers) namespaces(r *http.Request) []namespace {
	var apps []store.App
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			if _, ok := a.Current(); ok {
				apps = append(apps, a)
			}
		}
	})
	s, _ := h.d.Runtime.(runtime.Storage)
	var out []namespace
	for _, a := range apps {
		classes := doClasses(a)
		if len(classes) == 0 && s != nil {
			// Uploaded projects don't record their classes; ask the fleet.
			cells, _ := s.Cells(r.Context(), a.Name, 1000)
			for _, c := range cells {
				if !contains(classes, c.Class) {
					classes = append(classes, c.Class)
				}
			}
		}
		for _, c := range classes {
			out = append(out, namespace{App: a.Name, Class: c})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].Class < out[j].Class
	})
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (h *handlers) listNamespaces(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	out := []map[string]any{}
	for _, n := range h.namespaces(r) {
		out = append(out, map[string]any{
			"id": namespaceID(n.App, n.Class), "name": n.App + "_" + n.Class,
			"script": n.App, "class": n.Class, "use_sqlite": true,
		})
	}
	api.List(w, out)
}

func (h *handlers) listNamespaceObjects(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	s, ok := h.storage(w)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var ns *namespace
	for _, n := range h.namespaces(r) {
		if namespaceID(n.App, n.Class) == id {
			ns = &n
			break
		}
	}
	if ns == nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "namespace not found")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}
	cells, err := s.Cells(r.Context(), ns.App, 0)
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	out := []map[string]any{}
	for _, c := range cells {
		if c.Class == ns.Class && len(out) < limit {
			out = append(out, map[string]any{"id": c.ID, "hasStoredData": true})
		}
	}
	api.List(w, out)
}
