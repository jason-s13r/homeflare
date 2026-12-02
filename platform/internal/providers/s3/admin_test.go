package s3

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAccessKeys(t *testing.T) {
	var created map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=root/") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /rustfs/admin/v3/list-service-accounts":
			w.Write([]byte(`{"accounts":[{"accessKey":"AK1","name":"backup","accountStatus":"on","expiration":"9999-12-31T23:59:59Z"}]}`))
		case "PUT /rustfs/admin/v3/add-service-accounts":
			json.NewDecoder(r.Body).Decode(&created)
			w.Write([]byte(`{"credentials":{"accessKey":"AK2","secretKey":"SK2"}}`))
		case "DELETE /rustfs/admin/v3/delete-service-accounts":
			if r.URL.Query().Get("accessKey") != "AK1" {
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := &Client{Endpoint: srv.URL, Region: "us-east-1", AccessKey: "root", SecretKey: "secret"}
	ctx := context.Background()

	keys, err := c.AccessKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].AccessKey != "AK1" || keys[0].Expiration != nil {
		t.Fatalf("AccessKeys = %+v, %v", keys, err)
	}
	k, secret, err := c.CreateAccessKey(ctx, NewKey{Name: "photos", Buckets: []string{"r2-photos"}, ReadOnly: true})
	if err != nil || k.AccessKey != "AK2" || secret != "SK2" {
		t.Fatalf("CreateAccessKey = %+v, %q, %v", k, secret, err)
	}
	pol, _ := json.Marshal(created["policy"])
	if !strings.Contains(string(pol), "arn:aws:s3:::r2-photos/*") || strings.Contains(string(pol), `"s3:*"`) {
		t.Errorf("policy = %s", pol)
	}
	if err := c.DeleteAccessKey(ctx, "AK1"); err != nil {
		t.Errorf("DeleteAccessKey: %v", err)
	}
	// An S3 without the admin API says so.
	if _, err := (&Client{}).AccessKeys(ctx); err != ErrNoAdmin {
		t.Errorf("no endpoint: %v", err)
	}
}
