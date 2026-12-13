package homeflare

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/s3"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// The S3 manager: every bucket on the fleet's S3 server (RustFS, usually),
// standalone r2-<name> buckets for things that aren't Workers (backups,
// other tools), their objects, and access keys limited to some buckets.
// Fleet buckets belong to celld, so they're read-only here.

func registerS3(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/s3/buckets", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3Buckets))
	mux.HandleFunc("POST "+prefix+"/s3/buckets", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3CreateBucket))
	mux.HandleFunc("DELETE "+prefix+"/s3/buckets/{bucket}", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3DeleteBucket))
	mux.HandleFunc("GET "+prefix+"/s3/buckets/{bucket}/objects", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3List))
	mux.HandleFunc("GET "+prefix+"/s3/buckets/{bucket}/object", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3Get))
	mux.HandleFunc("PUT "+prefix+"/s3/buckets/{bucket}/object", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3Put))
	mux.HandleFunc("DELETE "+prefix+"/s3/buckets/{bucket}/object", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3Delete))
	mux.HandleFunc("GET "+prefix+"/s3/keys", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3Keys))
	mux.HandleFunc("POST "+prefix+"/s3/keys", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3CreateKey))
	mux.HandleFunc("DELETE "+prefix+"/s3/keys/{key}", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.s3DeleteKey))
}

// StandalonePrefix starts the names of buckets made in the S3 manager.
const StandalonePrefix = "r2-"

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

type bucketView struct {
	s3.Bucket
	Kind string `json:"kind"`          // fleet | standalone | other
	App  string `json:"app,omitempty"` // the Worker a fleet bucket belongs to
}

// fleetBuckets maps each fleet bucket to its Worker ("" for a shared one).
func (h *handlers) fleetBuckets() map[string]string {
	out := map[string]string{}
	cfg := h.d.Config
	if !cfg.BucketPerApp() {
		name, _, _ := strings.Cut(strings.TrimPrefix(cfg.Bucket, "s3://"), "/")
		out[name] = ""
		return out
	}
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			name, _, _ := strings.Cut(strings.TrimPrefix(cfg.AppBucket(a.Name), "s3://"), "/")
			out[name] = a.Name
		}
	})
	return out
}

func (h *handlers) bucketKind(name string) (kind, app string) {
	if a, ok := h.fleetBuckets()[name]; ok {
		return "fleet", a
	}
	if strings.HasPrefix(name, StandalonePrefix) {
		return "standalone", ""
	}
	return "other", ""
}

func s3Fail(w http.ResponseWriter, err error) {
	if errors.Is(err, s3.ErrNoAdmin) {
		api.Fail(w, http.StatusNotImplemented, api.CodeUnsupported, err.Error())
		return
	}
	api.Fail(w, http.StatusBadGateway, api.CodeInvalidRequest, err.Error())
}

func (h *handlers) s3Buckets(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	list, err := s3.FromEnv().ListBuckets(r.Context())
	if err != nil {
		s3Fail(w, err)
		return
	}
	out := make([]bucketView, 0, len(list))
	for _, b := range list {
		kind, app := h.bucketKind(b.Name)
		out = append(out, bucketView{b, kind, app})
	}
	api.OK(w, http.StatusOK, map[string]any{"buckets": out, "endpoint": s3.FromEnv().Endpoint, "prefix": StandalonePrefix})
}

// s3CreateBucket: {"name": "photos"} makes r2-photos.
func (h *handlers) s3CreateBucket(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Name string `json:"name"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	name := StandalonePrefix + strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.Name)), StandalonePrefix)
	if !bucketName.MatchString(name) || strings.Contains(name, "--") {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "Use lowercase letters, digits and single hyphens; with the r2- prefix the name has to fit in 63 characters.")
		return
	}
	if err := s3.FromEnv().EnsureBucket(r.Context(), name); err != nil {
		s3Fail(w, err)
		return
	}
	api.OK(w, http.StatusOK, bucketView{s3.Bucket{Name: name, CreatedOn: h.d.Now()}, "standalone", ""})
}

// writable refuses changes to fleet buckets, which celld manages.
func (h *handlers) writable(w http.ResponseWriter, bucket string) bool {
	if kind, app := h.bucketKind(bucket); kind == "fleet" {
		msg := "This is a Worker's fleet bucket; celld manages it, so it's read-only here."
		if app != "" {
			msg += " Delete the Worker (with its data) to remove it."
		}
		api.Fail(w, http.StatusForbidden, api.CodeInvalidRequest, msg)
		return false
	}
	return true
}

// s3DeleteBucket: ?force=true empties it first.
func (h *handlers) s3DeleteBucket(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	bucket := r.PathValue("bucket")
	if !h.writable(w, bucket) {
		return
	}
	c := s3.FromEnv()
	if r.URL.Query().Get("force") == "true" {
		if _, err := c.DeletePrefix(r.Context(), bucket, ""); err != nil {
			s3Fail(w, err)
			return
		}
	}
	if err := c.DeleteBucket(r.Context(), bucket); err != nil {
		s3Fail(w, err)
		return
	}
	api.OK(w, http.StatusOK, nil)
}

func (h *handlers) s3List(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	q := r.URL.Query()
	l, err := s3.FromEnv().List(r.Context(), r.PathValue("bucket"), q.Get("prefix"), "/", q.Get("cursor"), 500)
	if err != nil {
		s3Fail(w, err)
		return
	}
	kind, app := h.bucketKind(r.PathValue("bucket"))
	api.OK(w, http.StatusOK, map[string]any{"listing": l, "kind": kind, "app": app})
}

func (h *handlers) s3Get(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	key := r.URL.Query().Get("key")
	res, err := s3.FromEnv().Get(r.Context(), r.PathValue("bucket"), key)
	if err != nil {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, err.Error())
		return
	}
	defer res.Body.Close()
	for _, k := range []string{"Content-Type", "Content-Length", "ETag", "Last-Modified"} {
		if v := res.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(key)}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, res.Body)
}

// s3Put streams the request body into the object; it needs a length.
func (h *handlers) s3Put(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	bucket, key := r.PathValue("bucket"), r.URL.Query().Get("key")
	if !h.writable(w, bucket) {
		return
	}
	if key == "" || strings.HasPrefix(key, "/") {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "a key is needed")
		return
	}
	size := r.ContentLength
	if size < 0 {
		size, _ = strconv.ParseInt(r.Header.Get("X-Content-Length"), 10, 64)
	}
	if size < 0 {
		api.Fail(w, http.StatusLengthRequired, api.CodeInvalidRequest, "the upload needs a Content-Length")
		return
	}
	if err := s3.FromEnv().Put(r.Context(), bucket, key, r.Body, size, r.Header.Get("Content-Type")); err != nil {
		s3Fail(w, err)
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"key": key, "size": size})
}

// s3Delete removes ?key=, or everything under ?prefix=.
func (h *handlers) s3Delete(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	bucket := r.PathValue("bucket")
	if !h.writable(w, bucket) {
		return
	}
	q := r.URL.Query()
	c := s3.FromEnv()
	if p := q.Get("prefix"); p != "" {
		n, err := c.DeletePrefix(r.Context(), bucket, p)
		if err != nil {
			s3Fail(w, err)
			return
		}
		api.OK(w, http.StatusOK, map[string]int{"deleted": n})
		return
	}
	if err := c.Delete(r.Context(), bucket, q.Get("key")); err != nil {
		s3Fail(w, err)
		return
	}
	api.OK(w, http.StatusOK, map[string]int{"deleted": 1})
}

func (h *handlers) s3Keys(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	keys, err := s3.FromEnv().AccessKeys(r.Context())
	if err != nil {
		s3Fail(w, err)
		return
	}
	api.OK(w, http.StatusOK, keys)
}

// s3CreateKey: {"name", "description", "buckets": [...], "read_only", "expires_in_days"}.
func (h *handlers) s3CreateKey(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	var req struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Buckets     []string `json:"buckets"`
		ReadOnly    bool     `json:"read_only"`
		ExpiresIn   int      `json:"expires_in_days"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Buckets) == 0 {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "pick at least one bucket")
		return
	}
	for _, b := range req.Buckets {
		if kind, _ := h.bucketKind(b); kind == "fleet" && !req.ReadOnly {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, b+" is a fleet bucket: keys for it can only read, since celld writes it")
			return
		}
	}
	k := s3.NewKey{Name: strings.TrimSpace(req.Name), Description: strings.TrimSpace(req.Description), Buckets: req.Buckets, ReadOnly: req.ReadOnly}
	if req.ExpiresIn > 0 {
		t := h.d.Now().Add(time.Duration(req.ExpiresIn) * 24 * time.Hour)
		k.Expiration = &t
	}
	key, secret, err := s3.FromEnv().CreateAccessKey(r.Context(), k)
	if err != nil {
		s3Fail(w, err)
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"key": key, "secret_key": secret})
}

func (h *handlers) s3DeleteKey(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if err := s3.FromEnv().DeleteAccessKey(r.Context(), r.PathValue("key")); err != nil {
		s3Fail(w, err)
		return
	}
	api.OK(w, http.StatusOK, nil)
}
