package cloudflare

// R2's S3-compatible API, at https://<account id>.r2.<domain> (path-style:
// /<bucket>/<key>), as https://<account id>.r2.cloudflarestorage.com is on
// Cloudflare. A pool's name works in place of its account id. Requests are
// signed with SigV4 (see s3sig.go) by API tokens, whose R2 permissions
// apply. Objects go through the same storage as the R2 API and bindings.

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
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
	s3NS         = "http://s3.amazonaws.com/doc/2006-03-01/"
	maxS3Object  = 5 << 30 // R2's largest single upload and part
	maxS3Parts   = 10000
	uploadMaxAge = 7 * 24 * time.Hour
	// maxRune sorts after every key that starts with a given prefix.
	maxRune = "\U0010FFFF"
)

// S3 serves R2's S3 API for hosts under .r2.<domain>.
type S3 struct {
	h *handlers
	// Uploads holds multipart uploads' parts until they complete.
	Uploads string
}

// NewS3 returns the S3 API; uploads is a directory for multipart parts.
func NewS3(d *api.Deps, uploads string) *S3 { return &S3{h: &handlers{d}, Uploads: uploads} }

// Host reports whether host is one of the S3 API's (<label>.r2.<domain>).
func (s *S3) Host(host string) bool {
	if h, _, ok := strings.Cut(host, ":"); ok {
		host = h
	}
	d := s.h.d.Config.Domain
	return d != "" && strings.HasSuffix(strings.ToLower(host), ".r2."+d)
}

type s3req struct {
	w      http.ResponseWriter
	r      *http.Request
	p      auth.Principal
	scope  string
	target auth.Target // the account, for a token limited to some
	main   string
	bucket string
	key    string
	body   io.Reader
	size   int64
}

func (s *S3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := &s3req{w: w, r: r}
	host, _, _ := strings.Cut(strings.ToLower(r.Host), ":")
	label := strings.TrimSuffix(host, ".r2."+s.h.d.Config.Domain)
	// Virtual-hosted style: <bucket>.<account>.r2.<domain>.
	if i := strings.LastIndex(label, "."); i >= 0 {
		q.bucket, label = label[:i], label[i+1:]
	}
	scope, ok := s.h.accountPool(label)
	if !ok {
		s.fail(q, &s3Error{404, "NoSuchBucket", "No account or pool is called " + label})
		return
	}
	q.scope = scope
	s.h.d.Store.View(func(st store.State) {
		q.target, q.main = auth.Target{Account: api.AccountOf(&st, label)}, st.Account.ID
	})
	rest := strings.TrimPrefix(r.URL.Path, "/")
	if q.bucket == "" {
		q.bucket, q.key, _ = strings.Cut(rest, "/")
	} else {
		q.key = rest
	}
	var p auth.Principal
	var sp sigParts
	var e *s3Error
	s.h.d.Store.View(func(st store.State) { p, sp, e = s3Auth(st, r, s.h.d.Now()) })
	if e != nil {
		s.fail(q, e)
		return
	}
	q.p = p
	q.body, q.size = s3Body(r, sp.payload)
	// Big objects take longer than the platform's usual deadlines.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	if e := s.route(q); e != nil {
		s.fail(q, e)
	}
}

func (s *S3) fail(q *s3req, e *s3Error) {
	q.w.Header().Set("Content-Type", "application/xml")
	q.w.WriteHeader(e.Status)
	if q.r.Method == http.MethodHead {
		return
	}
	res := q.r.URL.Path
	_ = xml.NewEncoder(q.w).Encode(struct {
		XMLName  xml.Name `xml:"Error"`
		Code     string
		Message  string
		Resource string
	}{Code: e.Code, Message: e.Message, Resource: res})
}

func writeXML(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, xml.Header)
	_ = xml.NewEncoder(w).Encode(v)
}

func notImplemented(what string) *s3Error {
	return &s3Error{501, "NotImplemented", what + " isn't supported"}
}

func (s *S3) route(q *s3req) *s3Error {
	r, qs := q.r, q.r.URL.Query()
	has := func(k string) bool { _, ok := qs[k]; return ok }
	read := func() *s3Error {
		if !q.p.CanOn(auth.R2Read, q.target, q.main) {
			return &s3Error{403, "AccessDenied", "The token lacks Workers R2 Storage Read"}
		}
		return nil
	}
	write := func() *s3Error {
		if !q.p.CanOn(auth.R2Edit, q.target, q.main) {
			return &s3Error{403, "AccessDenied", "The token lacks Workers R2 Storage Write"}
		}
		return nil
	}
	switch {
	case q.bucket == "":
		if r.Method != http.MethodGet {
			return &s3Error{405, "MethodNotAllowed", "The specified method is not allowed against this resource."}
		}
		if e := read(); e != nil {
			return e
		}
		return s.listBuckets(q)
	case q.key == "":
		switch r.Method {
		case http.MethodPut:
			if e := write(); e != nil {
				return e
			}
			return s.createBucket(q)
		case http.MethodDelete:
			if e := write(); e != nil {
				return e
			}
			return s.deleteBucket(q)
		case http.MethodPost:
			if !has("delete") {
				return notImplemented("This POST")
			}
			if e := write(); e != nil {
				return e
			}
			return s.deleteObjects(q)
		}
		if e := read(); e != nil {
			return e
		}
		b, st, e := s.bucket(q, false)
		if e != nil {
			return e
		}
		switch {
		case r.Method == http.MethodHead:
			q.w.WriteHeader(http.StatusOK)
			return nil
		case has("location"):
			writeXML(q.w, 200, struct {
				XMLName xml.Name `xml:"LocationConstraint"`
				NS      string   `xml:"xmlns,attr"`
				Value   string   `xml:",chardata"`
			}{NS: s3NS, Value: "auto"})
			return nil
		case has("versioning"):
			writeXML(q.w, 200, struct {
				XMLName xml.Name `xml:"VersioningConfiguration"`
				NS      string   `xml:"xmlns,attr"`
			}{NS: s3NS})
			return nil
		case has("uploads"):
			return s.listUploads(q, b)
		case has("acl"), has("cors"), has("lifecycle"), has("policy"), has("tagging"), has("encryption"), has("website"), has("logging"), has("notification"), has("object-lock"), has("replication"):
			return notImplemented("Bucket configuration")
		}
		return s.listObjects(q, b, st)
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if e := read(); e != nil {
			return e
		}
		if has("uploadId") {
			return s.listParts(q)
		}
		if has("acl") || has("tagging") || has("attributes") || has("retention") || has("legal-hold") {
			return notImplemented("Object configuration")
		}
		return s.getObject(q)
	case http.MethodPut:
		if e := write(); e != nil {
			return e
		}
		if has("uploadId") {
			if r.Header.Get("X-Amz-Copy-Source") != "" {
				return notImplemented("UploadPartCopy")
			}
			return s.uploadPart(q)
		}
		if has("acl") || has("tagging") {
			return notImplemented("Object configuration")
		}
		if r.Header.Get("X-Amz-Copy-Source") != "" {
			return s.copyObject(q)
		}
		return s.putObject(q)
	case http.MethodPost:
		if e := write(); e != nil {
			return e
		}
		switch {
		case has("uploads"):
			return s.createUpload(q)
		case has("uploadId"):
			return s.completeUpload(q)
		}
		return notImplemented("This POST")
	case http.MethodDelete:
		if e := write(); e != nil {
			return e
		}
		if has("uploadId") {
			return s.abortUpload(q)
		}
		b, st, e := s.bucket(q, true)
		if e != nil {
			return e
		}
		if err := st.R2Delete(q.r.Context(), b.App, b.Name, q.key); err != nil {
			return internalErr(err)
		}
		q.w.WriteHeader(http.StatusNoContent)
		return nil
	}
	return &s3Error{405, "MethodNotAllowed", "The specified method is not allowed against this resource."}
}

func internalErr(err error) *s3Error {
	if errors.Is(err, errBadDigest) {
		return &s3Error{400, "XAmzContentSHA256Mismatch", err.Error()}
	}
	var re *runtime.R2Error
	if errors.As(err, &re) {
		if e, ok := r2Errors[re.Code]; ok {
			return &s3Error{e.status, e.code, re.Message}
		}
	}
	return &s3Error{500, "InternalError", err.Error()}
}

// r2Errors are R2's error codes as S3 answers them.
var r2Errors = map[int]struct {
	status int
	code   string
}{
	10007:  {404, "NoSuchKey"},
	10011:  {400, "EntityTooSmall"},
	10012:  {400, "MetadataTooLarge"},
	10020:  {400, "InvalidArgument"},
	10024:  {404, "NoSuchUpload"},
	10025:  {400, "InvalidPart"},
	10031:  {412, "PreconditionFailed"},
	10048:  {400, "InvalidPart"}, // parts but the last of unequal size
	100100: {400, "EntityTooLarge"},
}

// bucket finds q.bucket in the account and where its objects are, as
// objectBucket does for the R2 API.
func (s *S3) bucket(q *s3req, writing bool) (store.R2Bucket, runtime.Storage, *s3Error) {
	return s.bucketNamed(q, q.bucket, writing)
}

func (s *S3) bucketNamed(q *s3req, name string, writing bool) (store.R2Bucket, runtime.Storage, *s3Error) {
	var b store.R2Bucket
	found := false
	s.h.d.Store.View(func(st store.State) {
		if p := st.FindR2(name); p != nil && inScope(q.scope, p.Pool, st, p.App) {
			b, found = *p, true
		}
	})
	if !found {
		return b, nil, &s3Error{404, "NoSuchBucket", "The specified bucket does not exist."}
	}
	if b.Pool != "" && s.h.d.Pools != nil {
		b.App = b.Pool
		return b, s.h.d.Pools.Storage(), nil
	}
	st, ok := s.h.d.Runtime.(runtime.Storage)
	if !ok {
		return b, nil, notImplemented("This runtime's storage")
	}
	if b.App == "" && writing {
		return b, nil, &s3Error{409, "InvalidBucketState", "No Worker binds " + b.Name + " yet. On Homeflare a celld bucket's objects live with the Worker that binds it: add the r2_buckets binding and deploy first."}
	}
	return b, st, nil
}

func (s *S3) listBuckets(q *s3req) *s3Error {
	type bucket struct {
		Name         string
		CreationDate string
	}
	var list []bucket
	s.h.d.Store.View(func(st store.State) {
		for _, b := range st.R2 {
			if inScope(q.scope, b.Pool, st, b.App) {
				list = append(list, bucket{b.Name, b.CreatedOn.UTC().Format(time.RFC3339)})
			}
		}
	})
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	writeXML(q.w, 200, struct {
		XMLName xml.Name `xml:"ListAllMyBucketsResult"`
		NS      string   `xml:"xmlns,attr"`
		Owner   struct{ ID, DisplayName string }
		Buckets []bucket `xml:"Buckets>Bucket"`
	}{NS: s3NS, Owner: struct{ ID, DisplayName string }{q.p.User.ID, q.p.User.Username}, Buckets: list})
	return nil
}

func (s *S3) createBucket(q *s3req) *s3Error {
	if !r2NameRe.MatchString(q.bucket) {
		return &s3Error{400, "InvalidBucketName", "Bucket names are 3-63 lowercase letters, digits and hyphens"}
	}
	var e *s3Error
	err := s.h.d.Store.Update(func(st *store.State) error {
		if b := st.FindR2(q.bucket); b != nil {
			if inScope(q.scope, b.Pool, *st, b.App) {
				return nil // already yours: S3 answers 200 in its default region
			}
			e = &s3Error{409, "BucketAlreadyExists", "The requested bucket name is not available."}
			return nil
		}
		st.R2 = append(st.R2, store.R2Bucket{Name: q.bucket, Pool: scopePool(q.scope), CreatedOn: s.h.d.Now()})
		return nil
	})
	if err != nil {
		return internalErr(err)
	}
	if e != nil {
		return e
	}
	q.w.Header().Set("Location", "/"+q.bucket)
	q.w.WriteHeader(http.StatusOK)
	return nil
}

// deleteBucket deletes an empty bucket that no Worker binds.
func (s *S3) deleteBucket(q *s3req) *s3Error {
	b, st, e := s.bucket(q, false)
	if e != nil {
		return e
	}
	if app := s.h.boundBy("r2_bucket", b.Name); app != "" {
		return &s3Error{409, "InvalidBucketState", "The Worker " + app + " binds the bucket. Remove the binding and redeploy first."}
	}
	if b.App != "" {
		if objs, _, err := st.R2List(q.r.Context(), b.App, b.Name, "", "", 1); err != nil {
			return internalErr(err)
		} else if len(objs) > 0 {
			return &s3Error{409, "BucketNotEmpty", "The bucket you tried to delete is not empty"}
		}
	}
	err := s.h.d.Store.Update(func(st *store.State) error {
		for i := range st.R2 {
			if st.R2[i].Name == b.Name {
				st.R2 = append(st.R2[:i], st.R2[i+1:]...)
				break
			}
		}
		return nil
	})
	if err != nil {
		return internalErr(err)
	}
	q.w.WriteHeader(http.StatusNoContent)
	return nil
}

// s3URL encodes for encoding-type=url, keeping "/".
func s3URL(s string) string { return strings.ReplaceAll(s3Escape(s), "%2F", "/") }

type s3Object struct {
	Key          string
	LastModified string
	ETag         string
	Size         int64
	StorageClass string
}

func (s *S3) listObjects(q *s3req, b store.R2Bucket, st runtime.Storage) *s3Error {
	qs := q.r.URL.Query()
	v2 := qs.Get("list-type") == "2"
	prefix, delim := qs.Get("prefix"), qs.Get("delimiter")
	max := 1000
	if v := qs.Get("max-keys"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return &s3Error{400, "InvalidArgument", "max-keys must be a number"}
		}
		max = min(n, 1000)
	}
	// Where to start: after a key, or after everything under a prefix.
	after := ""
	if v2 {
		after = qs.Get("start-after")
		if t := qs.Get("continuation-token"); t != "" {
			raw, err := base64.RawURLEncoding.DecodeString(t)
			if err != nil || len(raw) < 2 {
				return &s3Error{400, "InvalidArgument", "The continuation token is invalid"}
			}
			after = string(raw[2:])
			if raw[0] == 'p' {
				after += maxRune
			}
		}
	} else {
		after = qs.Get("marker")
		if delim != "" && strings.HasSuffix(after, delim) && strings.HasPrefix(after, prefix) {
			after += maxRune // a NextMarker that was a common prefix
		}
	}
	var objs []s3Object
	var prefixes []string
	truncated, last, lastIsPrefix := false, "", false
	count := 0
	cursor := after
	if b.App != "" {
	scan:
		for {
			page, next, err := st.R2List(q.r.Context(), b.App, b.Name, prefix, cursor, 1000)
			if err != nil {
				return internalErr(err)
			}
			restart := ""
			for _, o := range page {
				if delim != "" {
					if i := strings.Index(o.Key[len(prefix):], delim); i >= 0 {
						cp := o.Key[:len(prefix)+i+len(delim)]
						if count == max {
							truncated = true
							break scan
						}
						prefixes = append(prefixes, cp)
						count++
						last, lastIsPrefix = cp, true
						restart = cp + maxRune // skip the rest of the prefix
						break
					}
				}
				if count == max {
					truncated = true
					break scan
				}
				objs = append(objs, s3Object{o.Key, time.UnixMilli(o.Uploaded).UTC().Format("2006-01-02T15:04:05.000Z"), `"` + o.ETag + `"`, o.Size, "STANDARD"})
				count++
				last, lastIsPrefix = o.Key, false
			}
			switch {
			case restart != "":
				cursor = restart
			case next != "":
				cursor = next
			default:
				break scan
			}
		}
	}
	enc := qs.Get("encoding-type") == "url"
	e := func(s string) string {
		if enc {
			return s3URL(s)
		}
		return s
	}
	for i := range objs {
		objs[i].Key = e(objs[i].Key)
	}
	cps := make([]struct{ Prefix string }, len(prefixes))
	for i, p := range prefixes {
		cps[i].Prefix = e(p)
	}
	encType := ""
	if enc {
		encType = "url"
	}
	if v2 {
		next := ""
		if truncated {
			kind := "k:"
			if lastIsPrefix {
				kind = "p:"
			}
			next = base64.RawURLEncoding.EncodeToString([]byte(kind + last))
		}
		writeXML(q.w, 200, struct {
			XMLName               xml.Name `xml:"ListBucketResult"`
			NS                    string   `xml:"xmlns,attr"`
			Name                  string
			Prefix                string
			Delimiter             string `xml:",omitempty"`
			MaxKeys               int
			KeyCount              int
			IsTruncated           bool
			ContinuationToken     string `xml:",omitempty"`
			NextContinuationToken string `xml:",omitempty"`
			StartAfter            string `xml:",omitempty"`
			EncodingType          string `xml:",omitempty"`
			Contents              []s3Object
			CommonPrefixes        []struct{ Prefix string }
		}{NS: s3NS, Name: b.Name, Prefix: e(prefix), Delimiter: e(delim), MaxKeys: max, KeyCount: count, IsTruncated: truncated,
			ContinuationToken: qs.Get("continuation-token"), NextContinuationToken: next, StartAfter: e(qs.Get("start-after")),
			EncodingType: encType, Contents: objs, CommonPrefixes: cps})
		return nil
	}
	nextMarker := ""
	if truncated && delim != "" {
		nextMarker = e(last)
	}
	writeXML(q.w, 200, struct {
		XMLName        xml.Name `xml:"ListBucketResult"`
		NS             string   `xml:"xmlns,attr"`
		Name           string
		Prefix         string
		Marker         string
		NextMarker     string `xml:",omitempty"`
		Delimiter      string `xml:",omitempty"`
		MaxKeys        int
		IsTruncated    bool
		EncodingType   string `xml:",omitempty"`
		Contents       []s3Object
		CommonPrefixes []struct{ Prefix string }
	}{NS: s3NS, Name: b.Name, Prefix: e(prefix), Marker: e(qs.Get("marker")), NextMarker: nextMarker, Delimiter: e(delim), MaxKeys: max,
		IsTruncated: truncated, EncodingType: encType, Contents: objs, CommonPrefixes: cps})
	return nil
}

func objectHeaders(h http.Header, o runtime.R2Object) {
	ct := o.HTTPMetadata["contentType"]
	if ct == "" {
		ct = mime.TypeByExtension(path.Ext(o.Key))
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	h.Set("Content-Type", ct)
	for k, name := range map[string]string{
		"contentLanguage": "Content-Language", "contentDisposition": "Content-Disposition",
		"contentEncoding": "Content-Encoding", "cacheControl": "Cache-Control",
	} {
		if v := o.HTTPMetadata[k]; v != "" {
			h.Set(name, v)
		}
	}
	for k, v := range o.Custom {
		h["x-amz-meta-"+strings.ToLower(k)] = []string{v} // as S3 sends them
	}
	h.Set("ETag", `"`+o.ETag+`"`)
	h.Set("Last-Modified", time.UnixMilli(o.Uploaded).UTC().Format(http.TimeFormat))
	h.Set("Accept-Ranges", "bytes")
}

// parseRange reads a single "bytes=" range against size.
func parseRange(v string, size int64) (off, n int64, ok bool) {
	spec, found := strings.CutPrefix(v, "bytes=")
	if !found || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	a, b, _ := strings.Cut(spec, "-")
	switch {
	case a == "":
		k, err := strconv.ParseInt(b, 10, 64)
		if err != nil || k <= 0 {
			return 0, 0, false
		}
		k = min(k, size)
		return size - k, k, true
	default:
		start, err := strconv.ParseInt(a, 10, 64)
		if err != nil || start >= size {
			return 0, 0, false
		}
		end := size - 1
		if b != "" {
			if end, err = strconv.ParseInt(b, 10, 64); err != nil || end < start {
				return 0, 0, false
			}
			end = min(end, size-1)
		}
		return start, end - start + 1, true
	}
}

func (s *S3) getObject(q *s3req) *s3Error {
	b, st, e := s.bucket(q, false)
	if e != nil {
		return e
	}
	if b.App == "" {
		return &s3Error{404, "NoSuchKey", "The specified key does not exist."}
	}
	o, err := st.R2Head(q.r.Context(), b.App, b.Name, q.key)
	if errors.Is(err, runtime.ErrNotFound) {
		return &s3Error{404, "NoSuchKey", "The specified key does not exist."}
	} else if err != nil {
		return internalErr(err)
	}
	etag := `"` + o.ETag + `"`
	if m := q.r.Header.Get("If-Match"); m != "" && m != "*" && !strings.Contains(m, etag) {
		return &s3Error{412, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold"}
	}
	hdr := q.w.Header()
	objectHeaders(hdr, o)
	if m := q.r.Header.Get("If-None-Match"); m != "" && (m == "*" || strings.Contains(m, etag)) {
		q.w.WriteHeader(http.StatusNotModified)
		return nil
	}
	off, n := int64(0), o.Size
	status := http.StatusOK
	if rg := q.r.Header.Get("Range"); rg != "" && o.Size > 0 {
		var ok bool
		if off, n, ok = parseRange(rg, o.Size); !ok {
			hdr.Set("Content-Range", fmt.Sprintf("bytes */%d", o.Size))
			return &s3Error{416, "InvalidRange", "The requested range is not satisfiable"}
		}
		hdr.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, off+n-1, o.Size))
		status = http.StatusPartialContent
	}
	hdr.Set("Content-Length", strconv.FormatInt(n, 10))
	q.w.WriteHeader(status)
	if q.r.Method == http.MethodHead || n == 0 {
		return nil
	}
	if status == http.StatusOK {
		err = st.R2Get(q.r.Context(), b.App, b.Name, q.key, q.w)
	} else if rg, ok := st.(runtime.R2Ranger); ok {
		err = rg.R2GetRange(q.r.Context(), b.App, b.Name, q.key, off, n, q.w)
	} else {
		err = st.R2Get(q.r.Context(), b.App, b.Name, q.key, &window{w: q.w, skip: off, left: n})
	}
	if err != nil {
		s.h.d.Log.Warn("s3 get", "bucket", b.Name, "key", q.key, "err", err)
	}
	return nil
}

// window passes on left bytes after skipping skip.
type window struct {
	w          io.Writer
	skip, left int64
}

func (x *window) Write(p []byte) (int, error) {
	n := len(p)
	if x.skip > 0 {
		k := min(x.skip, int64(len(p)))
		x.skip -= k
		p = p[k:]
	}
	if int64(len(p)) > x.left {
		p = p[:x.left]
	}
	if len(p) > 0 {
		if _, err := x.w.Write(p); err != nil {
			return 0, err
		}
		x.left -= int64(len(p))
	}
	return n, nil
}

// putOpts reads an upload's metadata from its headers.
func putOpts(h http.Header) runtime.R2Put {
	opts := runtime.R2Put{
		ContentType: h.Get("Content-Type"), ContentLanguage: h.Get("Content-Language"),
		ContentDisposition: h.Get("Content-Disposition"), CacheControl: h.Get("Cache-Control"),
	}
	// aws-chunked is the transfer's encoding, not the object's.
	var enc []string
	for _, e := range strings.Split(h.Get("Content-Encoding"), ",") {
		if e = strings.TrimSpace(e); e != "" && e != "aws-chunked" {
			enc = append(enc, e)
		}
	}
	opts.ContentEncoding = strings.Join(enc, ",")
	for k, v := range h {
		if name, ok := strings.CutPrefix(strings.ToLower(k), "x-amz-meta-"); ok && name != "" && len(v) > 0 {
			if opts.Custom == nil {
				opts.Custom = map[string]string{}
			}
			opts.Custom[name] = v[0]
		}
	}
	return opts
}

func validKey(k string) *s3Error {
	if k == "" || len(k) > 1024 {
		return &s3Error{400, "KeyTooLongError", "Object keys are 1-1024 bytes"}
	}
	return nil
}

func (s *S3) putObject(q *s3req) *s3Error {
	if e := validKey(q.key); e != nil {
		return e
	}
	if q.size > maxS3Object {
		return &s3Error{400, "EntityTooLarge", "Objects are at most 5 GiB in one upload: use a multipart upload"}
	}
	b, st, e := s.bucket(q, true)
	if e != nil {
		return e
	}
	opts := putOpts(q.r.Header)
	opts.Size = max(q.size, 0)
	if err := st.R2Put(q.r.Context(), b.App, b.Name, q.key, q.body, opts); err != nil {
		return internalErr(err)
	}
	if o, err := st.R2Head(q.r.Context(), b.App, b.Name, q.key); err == nil {
		q.w.Header().Set("ETag", `"`+o.ETag+`"`)
	}
	q.w.WriteHeader(http.StatusOK)
	return nil
}

func (s *S3) copyObject(q *s3req) *s3Error {
	if e := validKey(q.key); e != nil {
		return e
	}
	src := q.r.Header.Get("X-Amz-Copy-Source")
	if i := strings.Index(src, "?"); i >= 0 {
		src = src[:i]
	}
	if u, err := url.PathUnescape(src); err == nil {
		src = u
	}
	sb, sk, _ := strings.Cut(strings.TrimPrefix(src, "/"), "/")
	from, fst, e := s.bucketNamed(q, sb, false)
	if e != nil {
		return e
	}
	to, tst, e := s.bucket(q, true)
	if e != nil {
		return e
	}
	o, err := fst.R2Head(q.r.Context(), from.App, from.Name, sk)
	if errors.Is(err, runtime.ErrNotFound) || from.App == "" {
		return &s3Error{404, "NoSuchKey", "The specified key does not exist."}
	} else if err != nil {
		return internalErr(err)
	}
	opts := runtime.R2Put{
		ContentType: o.HTTPMetadata["contentType"], ContentLanguage: o.HTTPMetadata["contentLanguage"],
		ContentDisposition: o.HTTPMetadata["contentDisposition"], ContentEncoding: o.HTTPMetadata["contentEncoding"],
		CacheControl: o.HTTPMetadata["cacheControl"], Custom: o.Custom,
	}
	if strings.EqualFold(q.r.Header.Get("X-Amz-Metadata-Directive"), "REPLACE") {
		opts = putOpts(q.r.Header)
	}
	opts.Size = o.Size
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(fst.R2Get(q.r.Context(), from.App, from.Name, sk, pw)) }()
	err = tst.R2Put(q.r.Context(), to.App, to.Name, q.key, pr, opts)
	_ = pr.Close()
	if err != nil {
		return internalErr(err)
	}
	n, err := tst.R2Head(q.r.Context(), to.App, to.Name, q.key)
	if err != nil {
		return internalErr(err)
	}
	writeXML(q.w, 200, struct {
		XMLName      xml.Name `xml:"CopyObjectResult"`
		NS           string   `xml:"xmlns,attr"`
		LastModified string
		ETag         string
	}{NS: s3NS, LastModified: time.UnixMilli(n.Uploaded).UTC().Format("2006-01-02T15:04:05.000Z"), ETag: `"` + n.ETag + `"`})
	return nil
}

func (s *S3) deleteObjects(q *s3req) *s3Error {
	var in struct {
		Quiet   bool
		Objects []struct{ Key string } `xml:"Object"`
	}
	if err := xml.NewDecoder(io.LimitReader(q.body, 2<<20)).Decode(&in); err != nil {
		return &s3Error{400, "MalformedXML", "The XML you provided was not well-formed"}
	}
	if len(in.Objects) > 1000 {
		return &s3Error{400, "MalformedXML", "At most 1000 keys at once"}
	}
	b, st, e := s.bucket(q, true)
	if e != nil {
		return e
	}
	keys := make([]string, len(in.Objects))
	for i, o := range in.Objects {
		keys[i] = o.Key
	}
	type deleted struct{ Key string }
	type failed struct{ Key, Code, Message string }
	out := struct {
		XMLName xml.Name  `xml:"DeleteResult"`
		NS      string    `xml:"xmlns,attr"`
		Deleted []deleted `xml:"Deleted"`
		Errors  []failed  `xml:"Error"`
	}{NS: s3NS}
	if len(keys) > 0 {
		if err := st.R2Delete(q.r.Context(), b.App, b.Name, keys...); err != nil {
			for _, k := range keys {
				out.Errors = append(out.Errors, failed{k, "InternalError", err.Error()})
			}
		} else if !in.Quiet {
			for _, k := range keys {
				out.Deleted = append(out.Deleted, deleted{k})
			}
		}
	}
	writeXML(q.w, 200, out)
	return nil
}

// Multipart uploads. Where the bucket's storage offers R2Multipart (a
// pool's), each part streams into the store, which joins them on completion;
// the platform keeps only a record of the upload and its parts, for
// ListParts and ListMultipartUploads. Elsewhere parts wait on the
// platform's disk, and completing streams them, in order, into one object.

type upload struct {
	ID      string        `json:"id"`
	Scope   string        `json:"scope"`
	Bucket  string        `json:"bucket"`
	Key     string        `json:"key"`
	Opts    runtime.R2Put `json:"opts"`
	Created time.Time     `json:"created"`
	// Store is the store's upload id, for an upload whose parts it keeps,
	// in the pool App's bucket Name.
	Store string `json:"store,omitempty"`
	App   string `json:"app,omitempty"`
	Name  string `json:"name,omitempty"`
}

// maxStorePart is the largest part a pool's store takes: its bucket
// service holds a part in memory.
const maxStorePart = 64 << 20

// uploadIDRe is an upload's id, 32 hex digits: safe in a path.
var uploadIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (s *S3) uploadDir(id string) (string, *s3Error) {
	if !uploadIDRe.MatchString(id) {
		return "", &s3Error{404, "NoSuchUpload", "The specified multipart upload does not exist."}
	}
	return filepath.Join(s.Uploads, id), nil
}

func (s *S3) loadUpload(q *s3req) (upload, string, *s3Error) {
	dir, e := s.uploadDir(q.r.URL.Query().Get("uploadId"))
	if e != nil {
		return upload{}, "", e
	}
	var u upload
	b, err := os.ReadFile(filepath.Join(dir, "upload.json"))
	if err != nil || json.Unmarshal(b, &u) != nil || u.Scope != q.scope || u.Bucket != q.bucket || u.Key != q.key {
		return upload{}, "", &s3Error{404, "NoSuchUpload", "The specified multipart upload does not exist."}
	}
	return u, dir, nil
}

// sweepUploads removes uploads left unfinished for a week, aborting those
// whose parts a store keeps.
func (s *S3) sweepUploads() {
	entries, _ := os.ReadDir(s.Uploads)
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) <= uploadMaxAge {
			continue
		}
		dir := filepath.Join(s.Uploads, e.Name())
		var u upload
		if b, err := os.ReadFile(filepath.Join(dir, "upload.json")); err == nil && json.Unmarshal(b, &u) == nil && u.Store != "" {
			if m, ok := s.multipart(); ok {
				go func(u upload) {
					ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
					defer cancel()
					_ = m.R2AbortUpload(ctx, u.App, u.Name, u.Key, u.Store)
				}(u)
			}
		}
		_ = os.RemoveAll(dir)
	}
}

func (s *S3) createUpload(q *s3req) *s3Error {
	if e := validKey(q.key); e != nil {
		return e
	}
	b, st, e := s.bucket(q, true)
	if e != nil {
		return e
	}
	s.sweepUploads()
	u := upload{ID: auth.NewID(), Scope: q.scope, Bucket: q.bucket, Key: q.key, Opts: putOpts(q.r.Header), Created: s.h.d.Now()}
	if m, ok := st.(runtime.R2Multipart); ok {
		id, err := m.R2CreateUpload(q.r.Context(), b.App, b.Name, q.key, u.Opts)
		if err != nil {
			return internalErr(err)
		}
		u.Store, u.App, u.Name = id, b.App, b.Name
	}
	dir := filepath.Join(s.Uploads, u.ID)
	rec, _ := json.Marshal(u)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return internalErr(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "upload.json"), rec, 0o600); err != nil {
		return internalErr(err)
	}
	writeXML(q.w, 200, struct {
		XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
		NS       string   `xml:"xmlns,attr"`
		Bucket   string
		Key      string
		UploadId string
	}{NS: s3NS, Bucket: q.bucket, Key: q.key, UploadId: u.ID})
	return nil
}

func partNumber(v string) (int, *s3Error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > maxS3Parts {
		return 0, &s3Error{400, "InvalidArgument", "Part numbers are 1 to 10000"}
	}
	return n, nil
}

func (s *S3) uploadPart(q *s3req) *s3Error {
	u, dir, e := s.loadUpload(q)
	if e != nil {
		return e
	}
	n, e := partNumber(q.r.URL.Query().Get("partNumber"))
	if e != nil {
		return e
	}
	if u.Store != "" {
		return s.storePart(q, u, dir, n)
	}
	tmp, err := os.CreateTemp(dir, "part-*.tmp")
	if err != nil {
		return internalErr(err)
	}
	defer os.Remove(tmp.Name())
	h := md5.New()
	size, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(q.body, maxS3Object+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return internalErr(err)
	}
	if size > maxS3Object {
		return &s3Error{400, "EntityTooLarge", "Parts are at most 5 GiB"}
	}
	etag := hex.EncodeToString(h.Sum(nil))
	if err := os.Rename(tmp.Name(), filepath.Join(dir, fmt.Sprintf("%05d.%s", n, etag))); err != nil {
		return internalErr(err)
	}
	// A part uploaded again replaces the earlier one.
	old, _ := filepath.Glob(filepath.Join(dir, fmt.Sprintf("%05d.*", n)))
	for _, f := range old {
		if filepath.Base(f) != fmt.Sprintf("%05d.%s", n, etag) {
			_ = os.Remove(f)
		}
	}
	q.w.Header().Set("ETag", `"`+etag+`"`)
	q.w.WriteHeader(http.StatusOK)
	return nil
}

// storePart streams a part into the store, and records its etag and size.
func (s *S3) storePart(q *s3req, u upload, dir string, n int) *s3Error {
	if q.size > maxStorePart {
		return &s3Error{400, "EntityTooLarge", "Parts are at most 64 MiB here: use a smaller part size"}
	}
	m, ok := s.multipart()
	if !ok {
		return &s3Error{404, "NoSuchUpload", "The specified multipart upload does not exist."}
	}
	body := &counter{r: io.LimitReader(q.body, maxStorePart+1)}
	etag, err := m.R2UploadPart(q.r.Context(), u.App, u.Name, u.Key, u.Store, n, body, max(q.size, 0))
	if err != nil {
		return internalErr(err)
	}
	if body.n > maxStorePart {
		return &s3Error{400, "EntityTooLarge", "Parts are at most 64 MiB here: use a smaller part size"}
	}
	// The record: <part>.<etag>, holding the part's size.
	old, _ := filepath.Glob(filepath.Join(dir, fmt.Sprintf("%05d.*", n)))
	name := filepath.Join(dir, fmt.Sprintf("%05d.%s", n, etag))
	if err := os.WriteFile(name+".tmp", []byte(strconv.FormatInt(body.n, 10)), 0o600); err != nil {
		return internalErr(err)
	}
	if err := os.Rename(name+".tmp", name); err != nil {
		return internalErr(err)
	}
	for _, f := range old {
		if f != name {
			_ = os.Remove(f)
		}
	}
	q.w.Header().Set("ETag", `"`+etag+`"`)
	q.w.WriteHeader(http.StatusOK)
	return nil
}

// multipart is the pools' store-kept uploads.
func (s *S3) multipart() (runtime.R2Multipart, bool) {
	if s.h.d.Pools == nil {
		return nil, false
	}
	m, ok := s.h.d.Pools.Storage().(runtime.R2Multipart)
	return m, ok
}

// counter counts the bytes read through it.
type counter struct {
	r io.Reader
	n int64
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

type part struct {
	n    int
	etag string
	path string
	size int64
}

// uploadParts lists an upload's parts: on disk, or (stored) the records of
// those in the store, which hold their sizes.
func uploadParts(dir string, stored bool) []part {
	files, _ := filepath.Glob(filepath.Join(dir, "[0-9][0-9][0-9][0-9][0-9].*"))
	var out []part
	for _, f := range files {
		base := filepath.Base(f)
		num, etag, _ := strings.Cut(base, ".")
		n, _ := strconv.Atoi(num)
		info, err := os.Stat(f)
		if err != nil || strings.HasSuffix(etag, ".tmp") {
			continue
		}
		size := info.Size()
		if stored {
			b, _ := os.ReadFile(f)
			size, _ = strconv.ParseInt(string(b), 10, 64)
		}
		out = append(out, part{n, etag, f, size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].n < out[j].n })
	return out
}

func (s *S3) completeUpload(q *s3req) *s3Error {
	u, dir, e := s.loadUpload(q)
	if e != nil {
		return e
	}
	var in struct {
		Parts []struct {
			PartNumber int
			ETag       string
		} `xml:"Part"`
	}
	if err := xml.NewDecoder(io.LimitReader(q.body, 4<<20)).Decode(&in); err != nil || len(in.Parts) == 0 {
		return &s3Error{400, "MalformedXML", "The XML you provided was not well-formed"}
	}
	for i, p := range in.Parts {
		if i > 0 && p.PartNumber <= in.Parts[i-1].PartNumber {
			return &s3Error{400, "InvalidPartOrder", "Parts must be in ascending order"}
		}
	}
	if u.Store != "" {
		return s.completeStored(q, u, dir, in.Parts)
	}
	have := map[int]part{}
	for _, p := range uploadParts(dir, false) {
		have[p.n] = p
	}
	var chosen []part
	var total int64
	sum := md5.New()
	for _, p := range in.Parts {
		got, ok := have[p.PartNumber]
		if !ok || strings.Trim(p.ETag, `"`) != got.etag {
			return &s3Error{400, "InvalidPart", fmt.Sprintf("Part %d wasn't uploaded, or its ETag differs", p.PartNumber)}
		}
		raw, _ := hex.DecodeString(got.etag)
		sum.Write(raw)
		chosen = append(chosen, got)
		total += got.size
	}
	b, st, e := s.bucket(q, true)
	if e != nil {
		return e
	}
	readers := make([]io.Reader, 0, len(chosen))
	var open []*os.File
	defer func() {
		for _, f := range open {
			f.Close()
		}
	}()
	for _, p := range chosen {
		f, err := os.Open(p.path)
		if err != nil {
			return internalErr(err)
		}
		open = append(open, f)
		readers = append(readers, f)
	}
	opts := u.Opts
	opts.Size = total
	if err := st.R2Put(q.r.Context(), b.App, b.Name, u.Key, io.MultiReader(readers...), opts); err != nil {
		return internalErr(err)
	}
	_ = os.RemoveAll(dir)
	etag := fmt.Sprintf(`"%s-%d"`, hex.EncodeToString(sum.Sum(nil)), len(chosen))
	if o, err := st.R2Head(q.r.Context(), b.App, b.Name, u.Key); err == nil {
		etag = `"` + o.ETag + `"`
	}
	writeXML(q.w, 200, struct {
		XMLName  xml.Name `xml:"CompleteMultipartUploadResult"`
		NS       string   `xml:"xmlns,attr"`
		Location string
		Bucket   string
		Key      string
		ETag     string
	}{NS: s3NS, Location: "/" + q.bucket + "/" + u.Key, Bucket: q.bucket, Key: u.Key, ETag: etag})
	return nil
}

// completeStored has the store join the parts.
func (s *S3) completeStored(q *s3req, u upload, dir string, chosen []struct {
	PartNumber int
	ETag       string
}) *s3Error {
	m, ok := s.multipart()
	if !ok {
		return &s3Error{404, "NoSuchUpload", "The specified multipart upload does not exist."}
	}
	parts := make([]runtime.R2Part, len(chosen))
	for i, p := range chosen {
		parts[i] = runtime.R2Part{Part: p.PartNumber, ETag: strings.Trim(p.ETag, `"`)}
	}
	o, err := m.R2CompleteUpload(q.r.Context(), u.App, u.Name, u.Key, u.Store, parts)
	if err != nil {
		return internalErr(err)
	}
	_ = os.RemoveAll(dir)
	writeXML(q.w, 200, struct {
		XMLName  xml.Name `xml:"CompleteMultipartUploadResult"`
		NS       string   `xml:"xmlns,attr"`
		Location string
		Bucket   string
		Key      string
		ETag     string
	}{NS: s3NS, Location: "/" + q.bucket + "/" + u.Key, Bucket: q.bucket, Key: u.Key, ETag: `"` + o.ETag + `"`})
	return nil
}

func (s *S3) abortUpload(q *s3req) *s3Error {
	u, dir, e := s.loadUpload(q)
	if e != nil {
		return e
	}
	if u.Store != "" {
		if m, ok := s.multipart(); ok {
			if err := m.R2AbortUpload(q.r.Context(), u.App, u.Name, u.Key, u.Store); err != nil {
				return internalErr(err)
			}
		}
	}
	_ = os.RemoveAll(dir)
	q.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *S3) listParts(q *s3req) *s3Error {
	u, dir, e := s.loadUpload(q)
	if e != nil {
		return e
	}
	type p struct {
		PartNumber   int
		ETag         string
		Size         int64
		LastModified string
	}
	var parts []p
	for _, x := range uploadParts(dir, u.Store != "") {
		mod := ""
		if info, err := os.Stat(x.path); err == nil {
			mod = info.ModTime().UTC().Format("2006-01-02T15:04:05.000Z")
		}
		parts = append(parts, p{x.n, `"` + x.etag + `"`, x.size, mod})
	}
	writeXML(q.w, 200, struct {
		XMLName     xml.Name `xml:"ListPartsResult"`
		NS          string   `xml:"xmlns,attr"`
		Bucket      string
		Key         string
		UploadId    string
		IsTruncated bool
		Parts       []p `xml:"Part"`
	}{NS: s3NS, Bucket: q.bucket, Key: q.key, UploadId: q.r.URL.Query().Get("uploadId"), Parts: parts})
	return nil
}

func (s *S3) listUploads(q *s3req, b store.R2Bucket) *s3Error {
	type up struct {
		Key       string
		UploadId  string
		Initiated string
	}
	var list []up
	entries, _ := os.ReadDir(s.Uploads)
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(s.Uploads, e.Name(), "upload.json"))
		var u upload
		if err == nil && json.Unmarshal(raw, &u) == nil && u.Scope == q.scope && u.Bucket == b.Name {
			list = append(list, up{u.Key, u.ID, u.Created.UTC().Format("2006-01-02T15:04:05.000Z")})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
	writeXML(q.w, 200, struct {
		XMLName     xml.Name `xml:"ListMultipartUploadsResult"`
		NS          string   `xml:"xmlns,attr"`
		Bucket      string
		IsTruncated bool
		Uploads     []up `xml:"Upload"`
	}{NS: s3NS, Bucket: b.Name, Uploads: list})
	return nil
}
