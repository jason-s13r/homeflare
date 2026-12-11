package s3

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Bucket is one of the account's buckets.
type Bucket struct {
	Name      string    `json:"name" xml:"Name"`
	CreatedOn time.Time `json:"created_on" xml:"CreationDate"`
}

func failure(op string, res *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var e struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(msg, &e) == nil && e.Code != "" {
		return fmt.Errorf("%s: %s: %s", op, e.Code, e.Message)
	}
	return fmt.Errorf("%s: %s %s", op, res.Status, strings.TrimSpace(string(msg)))
}

// ListBuckets lists every bucket the credentials can see.
func (c *Client) ListBuckets(ctx context.Context) ([]Bucket, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(c.url(""), "/")+"/", nil)
	if err != nil {
		return nil, err
	}
	if c.Endpoint == "" {
		req.URL.Host = "s3." + c.Region + ".amazonaws.com"
	}
	c.sign(req, nil)
	res, err := c.client(30 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, failure("list buckets", res)
	}
	var body struct {
		Buckets []Bucket `xml:"Buckets>Bucket"`
	}
	if err := xml.NewDecoder(res.Body).Decode(&body); err != nil {
		return nil, err
	}
	if body.Buckets == nil {
		body.Buckets = []Bucket{}
	}
	return body.Buckets, nil
}

// Put uploads an object of a known size, streaming the body.
func (c *Client) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) error {
	u := strings.TrimSuffix(c.url(bucket), "/") + "/" + escapeKey(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Content-Length", strconv.FormatInt(size, 10))
	c.signPayload(req, "UNSIGNED-PAYLOAD")
	res, err := c.client(30 * time.Minute).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return failure("put "+key, res)
	}
	return nil
}

// ErrPrecondition is a conditional write that lost: the object changed.
var ErrPrecondition = errors.New("the object changed since it was read")

// PutIf replaces an object only if its ETag is still etag (If-Match), or,
// with an empty etag, creates it only if it's absent (If-None-Match: *).
func (c *Client) PutIf(ctx context.Context, bucket, key string, body []byte, etag string) error {
	u := strings.TrimSuffix(c.url(bucket), "/") + "/" + escapeKey(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/json")
	if etag != "" {
		req.Header.Set("If-Match", etag)
	} else {
		req.Header.Set("If-None-Match", "*")
	}
	c.signPayload(req, "UNSIGNED-PAYLOAD")
	res, err := c.client(time.Minute).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusPreconditionFailed, http.StatusConflict:
		return ErrPrecondition
	}
	return failure("put "+key, res)
}

// Delete removes an object (deleting a missing one succeeds).
func (c *Client) Delete(ctx context.Context, bucket, key string) error {
	res, err := c.doQuery(ctx, http.MethodDelete, bucket, key, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusOK {
		return failure("delete "+key, res)
	}
	return nil
}

// DeletePrefix removes every object under prefix ("" empties the bucket)
// and returns how many it removed.
func (c *Client) DeletePrefix(ctx context.Context, bucket, prefix string) (int, error) {
	n, token := 0, ""
	for {
		page, err := c.List(ctx, bucket, prefix, "", token, 1000)
		if err != nil {
			return n, err
		}
		for _, o := range page.Objects {
			if err := c.Delete(ctx, bucket, o.Key); err != nil {
				return n, err
			}
			n++
		}
		if page.Next == "" {
			return n, nil
		}
		token = page.Next
	}
}

// DeleteBucket removes an empty bucket.
func (c *Client) DeleteBucket(ctx context.Context, bucket string) error {
	res, err := c.do(ctx, http.MethodDelete, bucket, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNotFound {
		return failure("delete bucket "+bucket, res)
	}
	return nil
}

func (c *Client) client(timeout time.Duration) *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: timeout}
}
