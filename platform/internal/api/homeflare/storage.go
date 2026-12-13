package homeflare

import (
	"io"
	"net/http"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/providers/s3"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Fleet storage: where each app's celld fleet keeps its data, and a
// read-only browser over it. Fleet data includes deployed secrets, so these
// routes need admin rights. Writing is left to celld: a hand-deleted object
// can break a fleet.

func registerStorage(mux *http.ServeMux, d *api.Deps, h *handlers) {
	mux.HandleFunc("GET "+prefix+"/storage", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.storageInfo))
	mux.HandleFunc("GET "+prefix+"/storage/{app}/list", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.storageList))
	mux.HandleFunc("GET "+prefix+"/storage/{app}/object", d.RequireRW(auth.SystemRead, auth.SystemEdit, h.storageObject))
}

// fleetLocation splits an app's fleet into bucket and key prefix.
func (h *handlers) fleetLocation(app string) (bucket, keyPrefix string) {
	loc := strings.TrimPrefix(h.d.Config.AppBucket(app), "s3://")
	bucket, keyPrefix, _ = strings.Cut(loc, "/")
	if keyPrefix != "" {
		keyPrefix = strings.TrimSuffix(keyPrefix, "/") + "/"
	}
	return bucket, keyPrefix
}

func (h *handlers) storageInfo(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	c := s3.FromEnv()
	mode := "bucket"
	if os.Getenv("HOMEFLARE_STORAGE") == "rustfs" {
		mode = "rustfs"
	}
	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = "AWS S3 (" + c.Region + ")"
	}
	type appStorage struct {
		App      string `json:"app"`
		Location string `json:"location"`
		Bucket   string `json:"bucket"`
		Prefix   string `json:"prefix,omitempty"`
	}
	apps := []appStorage{}
	h.d.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			b, p := h.fleetLocation(a.Name)
			apps = append(apps, appStorage{App: a.Name, Location: h.d.Config.AppBucket(a.Name), Bucket: b, Prefix: p})
		}
	})
	sort.Slice(apps, func(i, j int) bool { return apps[i].App < apps[j].App })
	backup := map[string]string{"bucket": os.Getenv("HOMEFLARE_BACKUP_BUCKET")}
	if backup["bucket"] != "" {
		backup["endpoint"] = os.Getenv("HOMEFLARE_BACKUP_ENDPOINT")
	}
	api.OK(w, http.StatusOK, map[string]any{
		"mode": mode, "endpoint": endpoint, "region": c.Region,
		"bucket": h.d.Config.Bucket, "bucket_per_app": h.d.Config.BucketPerApp(),
		"access_key": c.AccessKey, "apps": apps, "backup": backup,
	})
}

func (h *handlers) storageApp(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("app")
	ok := false
	h.d.Store.View(func(st store.State) { ok = st.FindApp(name) != nil })
	if !ok {
		api.Fail(w, http.StatusNotFound, api.CodeNotFound, "no such app")
	}
	return name, ok
}

// cleanRel keeps a path relative to the fleet root (no leading slash or ..).
func cleanRel(p string) (string, bool) {
	if p == "" {
		return "", true
	}
	trailing := strings.HasSuffix(p, "/")
	c := path.Clean("/" + p)[1:]
	if strings.Contains(p, "..") && c != strings.TrimSuffix(p, "/") {
		return "", false
	}
	if trailing && c != "" {
		c += "/"
	}
	return c, true
}

// storageList lists one folder of the app's fleet: ?prefix=deploy/&token=
func (h *handlers) storageList(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, ok := h.storageApp(w, r)
	if !ok {
		return
	}
	rel, ok := cleanRel(r.URL.Query().Get("prefix"))
	if !ok {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "bad prefix")
		return
	}
	bucket, base := h.fleetLocation(app)
	l, err := s3.FromEnv().List(r.Context(), bucket, base+rel, "/", r.URL.Query().Get("token"), 500)
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	for i := range l.Objects {
		l.Objects[i].Key = strings.TrimPrefix(l.Objects[i].Key, base)
	}
	for i := range l.Prefixes {
		l.Prefixes[i] = strings.TrimPrefix(l.Prefixes[i], base)
	}
	api.OK(w, http.StatusOK, l)
}

// storageObject downloads one object: ?key=deploy/current.json
func (h *handlers) storageObject(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	app, ok := h.storageApp(w, r)
	if !ok {
		return
	}
	rel, ok := cleanRel(r.URL.Query().Get("key"))
	if !ok || rel == "" || strings.HasSuffix(rel, "/") {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "bad key")
		return
	}
	bucket, base := h.fleetLocation(app)
	res, err := s3.FromEnv().Get(r.Context(), bucket, base+rel)
	if err != nil {
		api.Fail(w, http.StatusBadGateway, api.CodeInternal, err.Error())
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(path.Base(rel), `"`, "")+`"`)
	if res.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, res.Body)
}
