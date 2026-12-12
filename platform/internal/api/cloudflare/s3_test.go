package cloudflare

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/config"
	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// signRequest signs a request as an S3 client would (tests).
func signRequest(r *http.Request, keyID, secret, region string, now time.Time, payload string) {
	amz := now.UTC().Format("20060102T150405Z")
	r.Header.Set("X-Amz-Date", amz)
	r.Header.Set("X-Amz-Content-Sha256", payload)
	p := sigParts{keyID: keyID, date: amz[:8], region: region, service: "s3", amzDate: amz, payload: payload,
		signed: []string{"host", "x-amz-content-sha256", "x-amz-date"}}
	sig := s3Signature(r, p, secret)
	r.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s/%s/s3/aws4_request, SignedHeaders=%s, Signature=%s",
		sigAlgorithm, keyID, p.date, region, strings.Join(p.signed, ";"), sig))
}

type memR2 struct {
	objs map[string]runtime.R2Object
	data map[string][]byte
}

func (m *memR2) R2List(_ context.Context, _, bucket, prefix, after string, limit int) ([]runtime.R2Object, string, error) {
	var keys []string
	for k := range m.objs {
		if strings.HasPrefix(k, bucket+"/"+prefix) && k > bucket+"/"+after {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []runtime.R2Object
	for _, k := range keys {
		if len(out) == limit {
			return out, out[len(out)-1].Key, nil
		}
		out = append(out, m.objs[k])
	}
	return out, "", nil
}
func (m *memR2) R2Head(_ context.Context, _, bucket, key string) (runtime.R2Object, error) {
	o, ok := m.objs[bucket+"/"+key]
	if !ok {
		return o, runtime.ErrNotFound
	}
	return o, nil
}
func (m *memR2) R2Get(_ context.Context, _, bucket, key string, w io.Writer) error {
	_, err := w.Write(m.data[bucket+"/"+key])
	return err
}
func (m *memR2) R2Put(_ context.Context, _, bucket, key string, body io.Reader, opts runtime.R2Put) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	sum := md5.Sum(b)
	m.objs[bucket+"/"+key] = runtime.R2Object{Key: key, Size: int64(len(b)), ETag: hex.EncodeToString(sum[:]), Uploaded: 1, Custom: opts.Custom,
		HTTPMetadata: map[string]string{"contentType": opts.ContentType}}
	m.data[bucket+"/"+key] = b
	return nil
}
func (m *memR2) R2Delete(_ context.Context, _, bucket string, keys ...string) error {
	for _, k := range keys {
		delete(m.objs, bucket+"/"+k)
	}
	return nil
}
func (m *memR2) Cells(context.Context, string, int) ([]runtime.Cell, error) { return nil, nil }

type memPools struct {
	api.Pools
	s *memR2
}

func (p memPools) Storage() runtime.Storage { return p.s }

func TestS3(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	const admin, reader = "admin-token-value", "reader-token-value"
	_ = st.Update(func(s *store.State) error {
		s.Account.ID = "acct"
		s.Users = []store.User{{ID: "u", Username: "jo"}}
		s.Pools = []store.Pool{{ID: "0123456789abcdef0123456789abcdef", Name: "shop"}}
		s.R2 = []store.R2Bucket{{Name: "files", Pool: "shop"}, {Name: "other", Pool: "elsewhere"}}
		pol := func(g string) []store.Policy {
			return []store.Policy{{Effect: "allow", PermissionGroups: []store.PermissionRef{{ID: g}}}}
		}
		s.Tokens = []store.Token{
			{ID: "aaaa", UserID: "u", Hash: auth.Hash(admin), Status: "active", Policies: pol(auth.AdminGroupID)},
			{ID: "bbbb", UserID: "u", Hash: auth.Hash(reader), Status: "active", Policies: pol("a1b6f3c0e1d24f7f9a2b3c4d5e6f700a")},
		}
		return nil
	})
	mem := &memR2{objs: map[string]runtime.R2Object{}, data: map[string][]byte{}}
	d := &api.Deps{Store: st, Now: time.Now, Pools: memPools{s: mem}, Config: config.Config{Domain: "hf.test"}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s3 := NewS3(d, t.TempDir())
	do := func(method, target, body, keyID, secret string, hdr map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Host = "shop.r2.hf.test"
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		signRequest(r, keyID, secret, "auto", now, sha256Hex([]byte(body)))
		w := httptest.NewRecorder()
		s3.ServeHTTP(w, r)
		return w
	}
	adm := func(m, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
		return do(m, target, body, "aaaa", auth.Hash(admin), hdr)
	}
	if !s3.Host("0123456789abcdef0123456789abcdef.r2.hf.test") || s3.Host("api.hf.test") {
		t.Fatal("Host")
	}
	if w := adm("GET", "/", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "<Name>files</Name>") || strings.Contains(w.Body.String(), "other") {
		t.Fatalf("list buckets: %d %s", w.Code, w.Body)
	}
	for _, k := range []string{"a.txt", "dir/b.txt", "dir/c.txt", "dir/sub/d.txt", "e f.txt"} {
		if w := adm("PUT", "/files/"+strings.ReplaceAll(k, " ", "%20"), "hello "+k, map[string]string{"Content-Type": "text/plain", "X-Amz-Meta-Who": "jo"}); w.Code != 200 || w.Header().Get("ETag") == "" {
			t.Fatalf("put %s: %d %s", k, w.Code, w.Body)
		}
	}
	w := adm("GET", "/files/a.txt", "", nil)
	if w.Body.String() != "hello a.txt" || w.Header()["x-amz-meta-who"][0] != "jo" || w.Header().Get("Content-Type") != "text/plain" {
		t.Fatalf("get: %s %v", w.Body, w.Header())
	}
	if w := adm("GET", "/files/a.txt", "", map[string]string{"Range": "bytes=6-"}); w.Code != 206 || w.Body.String() != "a.txt" || w.Header().Get("Content-Range") != "bytes 6-10/11" {
		t.Fatalf("range: %d %q %s", w.Code, w.Body, w.Header().Get("Content-Range"))
	}
	if w := adm("GET", "/files/nope", "", nil); w.Code != 404 || !strings.Contains(w.Body.String(), "NoSuchKey") {
		t.Fatalf("missing: %d %s", w.Code, w.Body)
	}
	// One folder level, two to a page.
	w = adm("GET", "/files?list-type=2&delimiter=/&max-keys=2", "", nil)
	body := w.Body.String()
	if !strings.Contains(body, "<Key>a.txt</Key>") || !strings.Contains(body, "<Prefix>dir/</Prefix>") || !strings.Contains(body, "<IsTruncated>true</IsTruncated>") {
		t.Fatalf("list page 1: %s", body)
	}
	tok := body[strings.Index(body, "<NextContinuationToken>")+len("<NextContinuationToken>"):]
	tok = tok[:strings.Index(tok, "<")]
	w = adm("GET", "/files?list-type=2&delimiter=/&max-keys=2&continuation-token="+tok, "", nil)
	if b := w.Body.String(); !strings.Contains(b, "<Key>e f.txt</Key>") || strings.Contains(b, "dir/") || !strings.Contains(b, "<IsTruncated>false</IsTruncated>") {
		t.Fatalf("list page 2: %s", b)
	}
	if b := adm("GET", "/files?list-type=2&prefix=dir/", "", nil).Body.String(); strings.Count(b, "<Contents>") != 3 {
		t.Fatalf("list prefix: %s", b)
	}
	if w := adm("PUT", "/files/copy.txt", "", map[string]string{"X-Amz-Copy-Source": "/files/dir/b.txt"}); w.Code != 200 || mem.objs["files/copy.txt"].Custom["who"] != "jo" {
		t.Fatalf("copy: %d %s", w.Code, w.Body)
	}
	// Multipart.
	w = adm("POST", "/files/big.bin?uploads", "", nil)
	b := w.Body.String()
	id := b[strings.Index(b, "<UploadId>")+10:]
	id = id[:strings.Index(id, "<")]
	e1 := adm("PUT", "/files/big.bin?partNumber=1&uploadId="+id, "part one ", nil).Header().Get("ETag")
	e2 := adm("PUT", "/files/big.bin?partNumber=2&uploadId="+id, "part two", nil).Header().Get("ETag")
	done := fmt.Sprintf("<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>%s</ETag></Part><Part><PartNumber>2</PartNumber><ETag>%s</ETag></Part></CompleteMultipartUpload>", e1, e2)
	if w := adm("POST", "/files/big.bin?uploadId="+id, done, nil); w.Code != 200 || string(mem.data["files/big.bin"]) != "part one part two" {
		t.Fatalf("complete: %d %s", w.Code, w.Body)
	}
	if w := adm("POST", "/files?delete", "<Delete><Object><Key>a.txt</Key></Object><Object><Key>copy.txt</Key></Object></Delete>", nil); w.Code != 200 || len(mem.objs) != 5 {
		t.Fatalf("delete objects: %d %s %d", w.Code, w.Body, len(mem.objs))
	}
	if w := adm("DELETE", "/files", "", nil); w.Code != 409 || !strings.Contains(w.Body.String(), "BucketNotEmpty") {
		t.Fatalf("delete full bucket: %d %s", w.Code, w.Body)
	}
	if w := adm("PUT", "/empty", "", nil); w.Code != 200 {
		t.Fatalf("create bucket: %d %s", w.Code, w.Body)
	}
	if w := adm("DELETE", "/empty", "", nil); w.Code != 204 {
		t.Fatalf("delete bucket: %d %s", w.Code, w.Body)
	}
	// Other accounts' buckets, bad signatures and read-only tokens.
	if w := adm("GET", "/other/x", "", nil); w.Code != 404 {
		t.Fatalf("other pool's bucket: %d", w.Code)
	}
	if w := do("GET", "/files/dir/b.txt", "", "aaaa", "wrong", nil); w.Code != 403 || !strings.Contains(w.Body.String(), "SignatureDoesNotMatch") {
		t.Fatalf("bad signature: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/files/dir/b.txt", "", "bbbb", auth.Hash(reader), nil); w.Code != 200 {
		t.Fatalf("reader get: %d %s", w.Code, w.Body)
	}
	if w := do("PUT", "/files/x", "x", "bbbb", auth.Hash(reader), nil); w.Code != 403 {
		t.Fatalf("reader put: %d", w.Code)
	}
}
