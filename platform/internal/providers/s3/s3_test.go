package s3

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// AWS's documented example: "GET Bucket (List Objects)" in the Signature
// Version 4 header-based authentication examples.
func TestSignMatchesAWSExample(t *testing.T) {
	c := &Client{
		Region: "us-east-1", AccessKey: "AKIAIOSFODNN7EXAMPLE",
		SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		Now:       func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) },
	}
	req, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", nil)
	c.sign(req, nil)
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, " +
		"SignedHeaders=host;x-amz-content-sha256;x-amz-date, " +
		"Signature=34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("Authorization:\n%s\nwant:\n%s", got, want)
	}
}

func TestEnsureBucket(t *testing.T) {
	buckets := map[string]bool{"have": true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		name := strings.Trim(r.URL.Path, "/")
		switch r.Method {
		case http.MethodHead:
			if !buckets[name] {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodPut:
			buckets[name] = true
		}
	}))
	defer srv.Close()
	c := &Client{Endpoint: srv.URL, Region: "us-east-1", AccessKey: "k", SecretKey: "s"}
	for _, b := range []string{"have", "homeflare-tessera"} {
		if err := c.EnsureBucket(context.Background(), b); err != nil {
			t.Fatal(err)
		}
	}
	if !buckets["homeflare-tessera"] {
		t.Fatal("bucket not created")
	}
}
