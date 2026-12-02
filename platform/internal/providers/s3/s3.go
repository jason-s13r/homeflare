// Package s3 is the little of the S3 API the platform calls itself: making
// sure a per-app fleet bucket exists. It signs with AWS Signature Version 4
// and reads the same settings celld does (AWS_ACCESS_KEY_ID,
// AWS_SECRET_ACCESS_KEY, AWS_REGION, S3_ENDPOINT or AWS_ENDPOINT_URL).
package s3

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	Endpoint  string // e.g. http://homeflare:9000; empty means AWS
	Region    string
	AccessKey string
	SecretKey string
	HTTP      *http.Client
	Now       func() time.Time
}

// FromEnv builds a client from celld's environment variables.
func FromEnv() *Client {
	endpoint := os.Getenv("S3_ENDPOINT")
	if endpoint == "" {
		endpoint = os.Getenv("AWS_ENDPOINT_URL")
	}
	region := os.Getenv("AWS_REGION")
	if region == "" {
		region = "us-east-1"
	}
	return &Client{
		Endpoint: strings.TrimRight(endpoint, "/"), Region: region,
		AccessKey: os.Getenv("AWS_ACCESS_KEY_ID"), SecretKey: os.Getenv("AWS_SECRET_ACCESS_KEY"),
	}
}

// EnsureBucket creates the bucket unless it exists already.
func (c *Client) EnsureBucket(ctx context.Context, bucket string) error {
	res, err := c.do(ctx, http.MethodHead, bucket, nil)
	if err != nil {
		return err
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusForbidden:
		return fmt.Errorf("bucket %s: access denied (it may belong to another account, or the credentials can't read it)", bucket)
	}
	var body []byte
	if c.Endpoint == "" && c.Region != "us-east-1" {
		body = []byte(`<CreateBucketConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><LocationConstraint>` + c.Region + `</LocationConstraint></CreateBucketConfiguration>`)
	}
	res, err = c.do(ctx, http.MethodPut, bucket, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode == http.StatusOK || strings.Contains(string(msg), "BucketAlreadyOwnedByYou") {
		return nil
	}
	return fmt.Errorf("create bucket %s: %s %s", bucket, res.Status, strings.TrimSpace(string(msg)))
}

func (c *Client) url(bucket string) string {
	if c.Endpoint != "" {
		return c.Endpoint + "/" + bucket // path style, as celld uses with an endpoint
	}
	return "https://" + bucket + ".s3." + c.Region + ".amazonaws.com/"
}

func (c *Client) do(ctx context.Context, method, bucket string, body []byte) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(bucket), rd)
	if err != nil {
		return nil, err
	}
	c.sign(req, body)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return hc.Do(req)
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func hmacSHA(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// sign adds an AWS Signature Version 4 Authorization header.
func (c *Client) sign(req *http.Request, body []byte) {
	c.signPayload(req, sha(body))
}

// signPayload signs with a given payload hash ("UNSIGNED-PAYLOAD" for streams).
func (c *Client) signPayload(req *http.Request, payload string) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	t := now().UTC()
	amzDate, day := t.Format("20060102T150405Z"), t.Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payload)
	host := req.URL.Host
	req.Host = host

	headers := map[string]string{"host": host, "x-amz-content-sha256": payload, "x-amz-date": amzDate}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k + ":" + strings.TrimSpace(headers[k]) + "\n")
	}
	signed := strings.Join(names, ";")
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	canonical := strings.Join([]string{req.Method, path, canonicalQuery(req.URL.Query()), canonHeaders.String(), signed, payload}, "\n")
	scope := day + "/" + c.Region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha([]byte(canonical))
	key := hmacSHA(hmacSHA(hmacSHA(hmacSHA([]byte("AWS4"+c.SecretKey), day), c.Region), "s3"), "aws4_request")
	sig := hex.EncodeToString(hmacSHA(key, toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKey+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		for _, v := range q[k] {
			parts = append(parts, url.QueryEscape(k)+"="+strings.ReplaceAll(url.QueryEscape(v), "+", "%20"))
		}
	}
	return strings.Join(parts, "&")
}

// Object is one listed object.
type Object struct {
	Key          string    `json:"key" xml:"Key"`
	Size         int64     `json:"size" xml:"Size"`
	LastModified time.Time `json:"last_modified" xml:"LastModified"`
	ETag         string    `json:"etag" xml:"ETag"`
}

// Listing is one page of ListObjectsV2.
type Listing struct {
	Objects  []Object `json:"objects"`
	Prefixes []string `json:"prefixes"`
	Next     string   `json:"next,omitempty"` // continuation token
}

// List lists bucket under prefix, grouping by delimiter when given.
func (c *Client) List(ctx context.Context, bucket, prefix, delimiter, token string, max int) (Listing, error) {
	q := url.Values{"list-type": {"2"}}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if delimiter != "" {
		q.Set("delimiter", delimiter)
	}
	if token != "" {
		q.Set("continuation-token", token)
	}
	if max > 0 {
		q.Set("max-keys", strconv.Itoa(max))
	}
	res, err := c.doQuery(ctx, http.MethodGet, bucket, "", q)
	if err != nil {
		return Listing{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return Listing{}, fmt.Errorf("list %s: %s %s", bucket, res.Status, strings.TrimSpace(string(msg)))
	}
	var body struct {
		Contents       []Object `xml:"Contents"`
		CommonPrefixes []struct {
			Prefix string `xml:"Prefix"`
		} `xml:"CommonPrefixes"`
		IsTruncated           bool   `xml:"IsTruncated"`
		NextContinuationToken string `xml:"NextContinuationToken"`
	}
	if err := xml.NewDecoder(res.Body).Decode(&body); err != nil {
		return Listing{}, fmt.Errorf("list %s: %w", bucket, err)
	}
	out := Listing{Objects: body.Contents, Prefixes: []string{}}
	if out.Objects == nil {
		out.Objects = []Object{}
	}
	for i := range out.Objects {
		out.Objects[i].ETag = strings.Trim(out.Objects[i].ETag, `"`)
	}
	for _, p := range body.CommonPrefixes {
		out.Prefixes = append(out.Prefixes, p.Prefix)
	}
	if body.IsTruncated {
		out.Next = body.NextContinuationToken
	}
	return out, nil
}

// Get opens an object. The caller closes the body.
func (c *Client) Get(ctx context.Context, bucket, key string) (*http.Response, error) {
	res, err := c.doQuery(ctx, http.MethodGet, bucket, key, nil)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("get %s/%s: %s", bucket, key, res.Status)
	}
	return res, nil
}

func (c *Client) doQuery(ctx context.Context, method, bucket, key string, q url.Values) (*http.Response, error) {
	u := c.url(bucket)
	if key != "" {
		u = strings.TrimSuffix(u, "/") + "/" + escapeKey(key)
	}
	if len(q) > 0 {
		u += "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return nil, err
	}
	c.sign(req, nil)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Minute}
	}
	return hc.Do(req)
}

// escapeKey percent-encodes each path segment of an object key, as SigV4
// expects (slashes stay).
func escapeKey(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = strings.ReplaceAll(url.PathEscape(p), "+", "%2B")
	}
	return strings.Join(parts, "/")
}
