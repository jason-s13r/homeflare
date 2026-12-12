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
	s runtime.Storage
}

func (p memPools) Storage() runtime.Storage { return p.s }

type s3Do func(method, target, body, keyID, secret string, hdr map[string]string) *httptest.ResponseRecorder

const s3Admin, s3Reader = "admin-token-value", "reader-token-value"

// s3Fixture serves the S3 API for pool shop's bucket files, its objects in mem.
func s3Fixture(t *testing.T, mem runtime.Storage) (*S3, s3Do) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	admin, reader := s3Admin, s3Reader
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
	d := &api.Deps{Store: st, Now: time.Now, Pools: memPools{s: mem}, Config: config.Config{Domain: "hf.test"}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s3 := NewS3(d, t.TempDir())
	return s3, func(method, target, body, keyID, secret string, hdr map[string]string) *httptest.ResponseRecorder {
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
}

func TestS3(t *testing.T) {
	const admin, reader = s3Admin, s3Reader
	mem := &memR2{objs: map[string]runtime.R2Object{}, data: map[string][]byte{}}
	s3, do := s3Fixture(t, mem)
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

// partsR2 keeps multipart uploads' parts, as a pool's store does, with R2's
// rule that parts but the last are the same size.
type partsR2 struct {
	*memR2
	ups map[string]map[int][]byte
}

func (m *partsR2) R2CreateUpload(_ context.Context, _, bucket, key string, _ runtime.R2Put) (string, error) {
	id := fmt.Sprintf("up%d", len(m.ups))
	m.ups[id] = map[int][]byte{}
	return id, nil
}
func (m *partsR2) R2UploadPart(_ context.Context, _, _, _, upload string, part int, body io.Reader, _ int64) (string, error) {
	b, _ := io.ReadAll(body)
	if m.ups[upload] == nil {
		return "", &runtime.R2Error{Code: 10024, Message: "no such upload (10024)"}
	}
	m.ups[upload][part] = b
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:]), nil
}
func (m *partsR2) R2CompleteUpload(ctx context.Context, app, bucket, key, upload string, parts []runtime.R2Part) (runtime.R2Object, error) {
	var all []byte
	for i, p := range parts {
		b, ok := m.ups[upload][p.Part]
		sum := md5.Sum(b)
		if !ok || hex.EncodeToString(sum[:]) != p.ETag {
			return runtime.R2Object{}, &runtime.R2Error{Code: 10025, Message: "bad part (10025)"}
		}
		if i < len(parts)-1 && len(b) != len(m.ups[upload][parts[0].Part]) {
			return runtime.R2Object{}, &runtime.R2Error{Code: 10048, Message: "unequal parts (10048)"}
		}
		all = append(all, b...)
	}
	delete(m.ups, upload)
	_ = m.R2Put(ctx, app, bucket, key, strings.NewReader(string(all)), runtime.R2Put{})
	o := m.objs[bucket+"/"+key]
	o.ETag = fmt.Sprintf("%s-%d", o.ETag, len(parts))
	return o, nil
}
func (m *partsR2) R2AbortUpload(_ context.Context, _, _, _, upload string) error {
	delete(m.ups, upload)
	return nil
}

func TestS3StoredMultipart(t *testing.T) {
	mem := &partsR2{&memR2{objs: map[string]runtime.R2Object{}, data: map[string][]byte{}}, map[string]map[int][]byte{}}
	_, do := s3Fixture(t, mem)
	adm := func(m, target, body string) *httptest.ResponseRecorder {
		return do(m, target, body, "aaaa", auth.Hash(s3Admin), nil)
	}
	start := func() string {
		b := adm("POST", "/files/big.bin?uploads", "").Body.String()
		id := b[strings.Index(b, "<UploadId>")+10:]
		return id[:strings.Index(id, "<")]
	}
	id := start()
	e1 := adm("PUT", "/files/big.bin?partNumber=1&uploadId="+id, "aaaa").Header().Get("ETag")
	e2 := adm("PUT", "/files/big.bin?partNumber=2&uploadId="+id, "bb").Header().Get("ETag")
	if len(mem.ups["up0"]) != 2 {
		t.Fatalf("parts aren't in the store: %v", mem.ups)
	}
	if w := adm("GET", "/files/big.bin?uploadId="+id, ""); !strings.Contains(w.Body.String(), "<Size>4</Size>") || !strings.Contains(w.Body.String(), "<Size>2</Size>") {
		t.Fatalf("list parts: %s", w.Body)
	}
	xml := func(etags ...string) string {
		s := "<CompleteMultipartUpload>"
		for i, e := range etags {
			s += fmt.Sprintf("<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", i+1, e)
		}
		return s + "</CompleteMultipartUpload>"
	}
	if w := adm("POST", "/files/big.bin?uploadId="+id, xml(e1, `"nope"`)); w.Code != 400 || !strings.Contains(w.Body.String(), "InvalidPart") {
		t.Fatalf("bad etag: %d %s", w.Code, w.Body)
	}
	w := adm("POST", "/files/big.bin?uploadId="+id, xml(e1, e2))
	if w.Code != 200 || string(mem.data["files/big.bin"]) != "aaaabb" || !strings.Contains(w.Body.String(), "-2&#34;</ETag>") {
		t.Fatalf("complete: %d %s", w.Code, w.Body)
	}
	// Unequal parts, then an abort.
	id = start()
	e1 = adm("PUT", "/files/odd.bin?partNumber=1&uploadId="+id, "a").Header().Get("ETag")
	if e1 != "" {
		t.Fatal("part for another key")
	}
	e1 = adm("PUT", "/files/big.bin?partNumber=1&uploadId="+id, "a").Header().Get("ETag")
	e2 = adm("PUT", "/files/big.bin?partNumber=2&uploadId="+id, "bb").Header().Get("ETag")
	e3 := adm("PUT", "/files/big.bin?partNumber=3&uploadId="+id, "c").Header().Get("ETag")
	if w := adm("POST", "/files/big.bin?uploadId="+id, xml(e1, e2, e3)); w.Code != 400 || !strings.Contains(w.Body.String(), "InvalidPart") {
		t.Fatalf("unequal parts: %d %s", w.Code, w.Body)
	}
	if w := adm("DELETE", "/files/big.bin?uploadId="+id, ""); w.Code != 204 || len(mem.ups) != 0 {
		t.Fatalf("abort: %d %v", w.Code, mem.ups)
	}
	if w := adm("PUT", "/files/big.bin?partNumber=1&uploadId="+id, "a"); w.Code != 404 {
		t.Fatalf("part after abort: %d", w.Code)
	}
}
