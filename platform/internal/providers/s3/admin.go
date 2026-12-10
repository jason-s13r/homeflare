package s3

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RustFS's admin API (MinIO-compatible paths under /rustfs/admin/v3):
// service accounts, which are access keys derived from the root user with
// an embedded policy limiting them to some buckets.

// ErrNoAdmin means the S3 server has no RustFS admin API (AWS, R2, moto…).
var ErrNoAdmin = errors.New("this S3 server doesn't offer RustFS's admin API, so Homeflare can't manage its access keys")

// AccessKey is a service account as listed.
type AccessKey struct {
	AccessKey   string     `json:"access_key"`
	Name        string     `json:"name,omitempty"`
	Description string     `json:"description,omitempty"`
	Expiration  *time.Time `json:"expiration,omitempty"`
	Status      string     `json:"status,omitempty"`
}

// NewKey asks for a key limited to Buckets.
type NewKey struct {
	Name        string
	Description string
	Buckets     []string
	ReadOnly    bool
	Expiration  *time.Time
}

// Policy is the IAM policy NewKey embeds.
func (k NewKey) Policy() map[string]any {
	actions := []string{"s3:*"}
	if k.ReadOnly {
		actions = []string{"s3:GetObject", "s3:ListBucket", "s3:GetBucketLocation", "s3:ListBucketMultipartUploads"}
	}
	var resources []string
	for _, b := range k.Buckets {
		resources = append(resources, "arn:aws:s3:::"+b, "arn:aws:s3:::"+b+"/*")
	}
	return map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{
			{"Effect": "Allow", "Action": actions, "Resource": resources},
			// Listing buckets shows only names; tools like rclone call it first.
			{"Effect": "Allow", "Action": []string{"s3:ListAllMyBuckets"}, "Resource": []string{"arn:aws:s3:::*"}},
		},
	}
}

func (c *Client) admin(ctx context.Context, method, path string, q url.Values, body []byte, out any) error {
	if c.Endpoint == "" {
		return ErrNoAdmin
	}
	u := c.Endpoint + "/rustfs/admin/v3" + path
	if len(q) > 0 {
		u += "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.sign(req, body)
	res, err := c.client(30 * time.Second).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && strings.HasPrefix(path, "/list") {
		return ErrNoAdmin
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return failure("admin "+path, res)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out)
}

// AccessKeys lists the root user's service accounts.
func (c *Client) AccessKeys(ctx context.Context) ([]AccessKey, error) {
	var body struct {
		Accounts []struct {
			AccessKey   string     `json:"accessKey"`
			Name        string     `json:"name"`
			Description string     `json:"description"`
			Expiration  *time.Time `json:"expiration"`
			Status      string     `json:"accountStatus"`
		} `json:"accounts"`
	}
	if err := c.admin(ctx, http.MethodGet, "/list-service-accounts", nil, nil, &body); err != nil {
		return nil, err
	}
	out := []AccessKey{}
	for _, a := range body.Accounts {
		// A zero or far-future expiration means none.
		exp := a.Expiration
		if exp != nil && (exp.IsZero() || exp.Year() > 9000) {
			exp = nil
		}
		out = append(out, AccessKey{AccessKey: a.AccessKey, Name: a.Name, Description: a.Description, Expiration: exp, Status: a.Status})
	}
	return out, nil
}

// CreateAccessKey makes a service account and returns its secret, which
// isn't shown again.
func (c *Client) CreateAccessKey(ctx context.Context, k NewKey) (AccessKey, string, error) {
	req := map[string]any{"name": k.Name, "description": k.Description, "policy": k.Policy()}
	if k.Expiration != nil {
		req["expiration"] = k.Expiration.UTC().Format(time.RFC3339)
	}
	b, _ := json.Marshal(req)
	var res struct {
		Credentials struct {
			AccessKey  string     `json:"accessKey"`
			SecretKey  string     `json:"secretKey"`
			Expiration *time.Time `json:"expiration"`
		} `json:"credentials"`
	}
	if err := c.admin(ctx, http.MethodPut, "/add-service-accounts", nil, b, &res); err != nil {
		return AccessKey{}, "", err
	}
	if res.Credentials.AccessKey == "" || res.Credentials.SecretKey == "" {
		return AccessKey{}, "", fmt.Errorf("the server didn't return the new key")
	}
	return AccessKey{AccessKey: res.Credentials.AccessKey, Name: k.Name, Description: k.Description, Expiration: k.Expiration},
		res.Credentials.SecretKey, nil
}

// DeleteAccessKey removes a service account.
func (c *Client) DeleteAccessKey(ctx context.Context, accessKey string) error {
	return c.admin(ctx, http.MethodDelete, "/delete-service-accounts", url.Values{"accessKey": {accessKey}}, nil, nil)
}

// Capacity is the space on RustFS's disks, in bytes.
type Capacity struct {
	Total int64 `json:"total"`
	Used  int64 `json:"used"`
	Free  int64 `json:"free"`
}

// Capacity asks RustFS how much space its disks have and use.
func (c *Client) Capacity(ctx context.Context) (Capacity, error) {
	var body struct {
		Total int64 `json:"total_capacity"`
		Used  int64 `json:"total_used_capacity"`
		Free  int64 `json:"total_free_capacity"`
	}
	if err := c.admin(ctx, http.MethodGet, "/datausageinfo", nil, nil, &body); err != nil {
		return Capacity{}, err
	}
	return Capacity(body), nil
}
