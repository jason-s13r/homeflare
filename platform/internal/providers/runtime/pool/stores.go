package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
)

// Stores reads and writes a pool's KV namespaces and R2 buckets through its
// admin Worker, for the Dashboard and the Cloudflare API. Its methods take
// the pool where runtime.KV and runtime.Storage take an app.
type Stores struct{ R *Runtime }

var (
	_ runtime.KV      = Stores{}
	_ runtime.Storage = Stores{}
)

// call sends one request to the pool's admin Worker. A namespace or bucket
// the admin Worker doesn't bind yet (made since the pool last started)
// brings the pool up to date, once.
func (s Stores) call(ctx context.Context, pool, method, path string, body io.Reader, hdr http.Header, out io.Writer) error {
	return s.callH(ctx, pool, method, path, body, hdr, out, nil)
}

// callH is call that also hands back the answer's headers.
func (s Stores) callH(ctx context.Context, pool, method, path string, body io.Reader, hdr http.Header, out io.Writer, resHdr *http.Header) error {
	stream, streaming := body.(streamed)
	var buf []byte
	if body != nil && !streaming {
		b, err := io.ReadAll(body)
		if err != nil {
			return err
		}
		buf = b
	}
	for attempt := 0; ; attempt++ {
		var rd io.Reader = bytes.NewReader(buf)
		if streaming {
			if attempt > 0 {
				// A streamed body is read once: R2Put made sure the pool answers.
				return fmt.Errorf("the pool's admin Worker refused the upload; try again")
			}
			rd = stream.Reader
		}
		req, err := http.NewRequestWithContext(ctx, method, adminURL(pool)+path, rd)
		if err != nil {
			return err
		}
		if streaming && stream.size > 0 {
			req.ContentLength = stream.size
		}
		for k, v := range hdr {
			req.Header[k] = v
		}
		res, err := s.R.client().Do(req)
		if err != nil {
			if attempt == 0 && !streaming {
				if eerr := s.R.EnsurePool(ctx, pool); eerr == nil {
					continue
				}
			}
			return fmt.Errorf("the pool's admin Worker: %w", err)
		}
		if res.StatusCode < 300 {
			defer res.Body.Close()
			if resHdr != nil {
				*resHdr = res.Header
			}
			if out != nil {
				_, err = io.Copy(out, res.Body)
			}
			return err
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		var e struct {
			Error string `json:"error"`
			Code  int    `json:"code"`
		}
		_ = json.Unmarshal(b, &e)
		if res.StatusCode == http.StatusNotFound && strings.Contains(e.Error, "isn't in this pool") && attempt == 0 {
			if err := s.R.EnsurePool(ctx, pool); err != nil {
				return err
			}
			continue
		}
		if res.StatusCode == http.StatusNotFound && e.Error == "" {
			return runtime.ErrNotFound
		}
		if e.Error != "" && e.Code != 0 {
			return &runtime.R2Error{Code: e.Code, Message: e.Error}
		}
		if e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("the pool's admin Worker: HTTP %d", res.StatusCode)
	}
}

func (s Stores) json(ctx context.Context, pool, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	var buf bytes.Buffer
	if err := s.call(ctx, pool, method, path, body, http.Header{"Content-Type": {"application/json"}}, &buf); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(buf.Bytes(), out)
}

func storePath(kind, id, op, key string, q url.Values) string {
	p := "/" + kind + "/" + url.PathEscape(id) + "/" + op
	if key != "" {
		p += "/" + url.PathEscape(key)
	}
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	return p
}

func page(prefix, after string, limit int) url.Values {
	q := url.Values{}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if after != "" {
		q.Set("cursor", after)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	return q
}

func (s Stores) KVList(ctx context.Context, pool, namespace, prefix, after string, limit int) ([]runtime.KVKey, string, error) {
	var out struct {
		Keys   []runtime.KVKey `json:"keys"`
		Cursor string          `json:"cursor"`
	}
	err := s.json(ctx, pool, http.MethodGet, storePath("kv", namespace, "list", "", page(prefix, after, limit)), nil, &out)
	return out.Keys, out.Cursor, err
}

func (s Stores) KVGet(ctx context.Context, pool, namespace, key string, w io.Writer) error {
	return s.call(ctx, pool, http.MethodGet, storePath("kv", namespace, "get", key, nil), nil, nil, w)
}

func (s Stores) KVPut(ctx context.Context, pool, namespace string, puts []runtime.KVPut) error {
	return s.json(ctx, pool, http.MethodPost, storePath("kv", namespace, "put", "", nil), puts, nil)
}

func (s Stores) KVDelete(ctx context.Context, pool, namespace string, keys ...string) error {
	return s.json(ctx, pool, http.MethodPost, storePath("kv", namespace, "delete", "", nil), map[string]any{"keys": keys}, nil)
}

func (s Stores) R2List(ctx context.Context, pool, bucket, prefix, after string, limit int) ([]runtime.R2Object, string, error) {
	q := page(prefix, "", limit)
	if after != "" {
		q.Set("after", after)
	}
	var out struct {
		Objects []runtime.R2Object `json:"objects"`
		Cursor  string             `json:"cursor"`
	}
	err := s.json(ctx, pool, http.MethodGet, storePath("r2", bucket, "list", "", q), nil, &out)
	return out.Objects, out.Cursor, err
}

func (s Stores) R2Head(ctx context.Context, pool, bucket, key string) (runtime.R2Object, error) {
	var o runtime.R2Object
	err := s.json(ctx, pool, http.MethodGet, storePath("r2", bucket, "head", key, nil), nil, &o)
	return o, err
}

func (s Stores) R2Get(ctx context.Context, pool, bucket, key string, w io.Writer) error {
	return s.call(ctx, pool, http.MethodGet, storePath("r2", bucket, "get", key, nil), nil, nil, w)
}

// R2GetRange writes length bytes (all from offset when length < 0) of the
// object from offset. An admin Worker from before ranges sends the whole
// object, which is cut here.
func (s Stores) R2GetRange(ctx context.Context, pool, bucket, key string, offset, length int64, w io.Writer) error {
	q := url.Values{"offset": {strconv.FormatInt(offset, 10)}}
	if length >= 0 {
		q.Set("length", strconv.FormatInt(length, 10))
	}
	pr, pw := io.Pipe()
	var hdr http.Header
	done := make(chan error, 1)
	go func() {
		err := s.callH(ctx, pool, http.MethodGet, storePath("r2", bucket, "get", key, q), nil, nil, pw, &hdr)
		pw.CloseWithError(err)
		done <- err
	}()
	// The headers arrive before the first byte.
	first := make([]byte, 32<<10)
	n, rerr := io.ReadAtLeast(pr, first, 1)
	if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
		<-done
		return rerr
	}
	var rd io.Reader = io.MultiReader(bytes.NewReader(first[:n]), pr)
	if hdr.Get("X-Homeflare-Range") == "" {
		if _, err := io.CopyN(io.Discard, rd, offset); err != nil && err != io.EOF {
			return err
		}
		if length >= 0 {
			rd = io.LimitReader(rd, length)
		}
	}
	_, err := io.Copy(w, rd)
	_ = pr.CloseWithError(io.ErrClosedPipe)
	if derr := <-done; err == nil && derr != nil && derr != io.ErrClosedPipe && !strings.Contains(derr.Error(), "closed pipe") {
		err = derr
	}
	return err
}

// r2Headers carries an object's metadata to the admin Worker.
func r2Headers(opts runtime.R2Put) http.Header {
	h := http.Header{}
	for k, v := range map[string]string{
		"Content-Type": opts.ContentType, "Content-Language": opts.ContentLanguage,
		"Content-Disposition": opts.ContentDisposition, "X-Object-Encoding": opts.ContentEncoding, "Cache-Control": opts.CacheControl,
	} {
		if v != "" {
			h.Set(k, v)
		}
	}
	if len(opts.Custom) > 0 {
		b, _ := json.Marshal(opts.Custom)
		h.Set("X-Custom-Metadata", string(b))
	}
	return h
}

func (s Stores) R2Put(ctx context.Context, pool, bucket, key string, body io.Reader, opts runtime.R2Put) error {
	h := r2Headers(opts)
	// The body streams through, read once: first a small request, which
	// starts the pool or adds the bucket to it as any other does.
	if _, _, err := s.R2List(ctx, pool, bucket, "", "", 1); err != nil {
		return err
	}
	return s.call(ctx, pool, http.MethodPut, storePath("r2", bucket, "put", key, nil), streamed{body, opts.Size}, h, nil)
}

// R2CreateUpload starts a multipart upload in the bucket's store.
func (s Stores) R2CreateUpload(ctx context.Context, pool, bucket, key string, opts runtime.R2Put) (string, error) {
	var buf bytes.Buffer
	if err := s.call(ctx, pool, http.MethodPost, storePath("r2", bucket, "uploads", key, nil), nil, r2Headers(opts), &buf); err != nil {
		return "", err
	}
	var out struct {
		Upload string `json:"upload"`
	}
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil || out.Upload == "" {
		return "", fmt.Errorf("the pool's admin Worker didn't start the upload")
	}
	return out.Upload, nil
}

// R2UploadPart streams one part into the store and returns its etag.
func (s Stores) R2UploadPart(ctx context.Context, pool, bucket, key, upload string, part int, body io.Reader, size int64) (string, error) {
	var buf bytes.Buffer
	q := url.Values{"upload": {upload}, "part": {strconv.Itoa(part)}}
	if err := s.callH(ctx, pool, http.MethodPut, storePath("r2", bucket, "part", key, q), streamed{body, size}, nil, &buf, nil); err != nil {
		return "", err
	}
	var out struct {
		ETag string `json:"etag"`
	}
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil || out.ETag == "" {
		return "", fmt.Errorf("the pool's admin Worker didn't store the part")
	}
	return out.ETag, nil
}

// R2CompleteUpload joins the parts, in the store, into the object.
func (s Stores) R2CompleteUpload(ctx context.Context, pool, bucket, key, upload string, parts []runtime.R2Part) (runtime.R2Object, error) {
	var o runtime.R2Object
	err := s.json(ctx, pool, http.MethodPost, storePath("r2", bucket, "complete", key, url.Values{"upload": {upload}}), map[string]any{"parts": parts}, &o)
	return o, err
}

// R2AbortUpload drops an upload's parts.
func (s Stores) R2AbortUpload(ctx context.Context, pool, bucket, key, upload string) error {
	return s.json(ctx, pool, http.MethodPost, storePath("r2", bucket, "abort", key, url.Values{"upload": {upload}}), nil, nil)
}

// streamed is a request body sent as it's read, with its size when known.
type streamed struct {
	io.Reader
	size int64
}

func (s Stores) R2Delete(ctx context.Context, pool, bucket string, keys ...string) error {
	return s.json(ctx, pool, http.MethodPost, storePath("r2", bucket, "delete", "", nil), map[string]any{"keys": keys}, nil)
}

// Cells: a pool's Durable Objects aren't listed yet.
func (s Stores) Cells(ctx context.Context, pool string, limit int) ([]runtime.Cell, error) {
	return nil, nil
}

// KV is the pools' KV namespaces, by pool.
func (r *Runtime) KV() runtime.KV { return Stores{r} }

// Storage is the pools' R2 buckets, by pool.
func (r *Runtime) Storage() runtime.Storage { return Stores{r} }
