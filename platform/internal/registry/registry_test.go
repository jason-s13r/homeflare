package registry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRegistry(t *testing.T) {
	var lastAuth, lastPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuth, lastPath = r.Header.Get("Authorization"), r.URL.Path
		switch r.URL.Path {
		case "/v2/_catalog":
			_, _ = w.Write([]byte(`{"repositories":["acct/diffinery-runner"]}`))
		case "/v2/acct/diffinery-runner/tags/list":
			_, _ = w.Write([]byte(`{"name":"acct/diffinery-runner","tags":["b","a"]}`))
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	now := time.Unix(1_800_000_000, 0)
	s := &Service{Upstream: u, Host: "registry.example.test", Key: []byte("k"), Now: func() time.Time { return now }}
	do := func(method, path, password string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if password != "" {
			req.SetBasicAuth("v1", password)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}

	if rec := do("GET", "/v2/", ""); rec.Code != 401 || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "Basic") {
		t.Fatalf("no credentials: %d %v", rec.Code, rec.Header())
	}
	pull := s.Credentials(false, 15*time.Minute).Password
	push := s.Credentials(true, 15*time.Minute).Password
	if rec := do("GET", "/v2/acct/x/manifests/a", pull); rec.Code != 202 || lastAuth != "" {
		t.Fatalf("pull: %d, upstream saw auth %q", rec.Code, lastAuth)
	}
	if rec := do("POST", "/v2/acct/x/blobs/uploads/", pull); rec.Code != 401 {
		t.Fatalf("push with a pull credential: %d", rec.Code)
	}
	if rec := do("POST", "/v2/acct/x/blobs/uploads/", push); rec.Code != 202 || lastPath != "/v2/acct/x/blobs/uploads/" {
		t.Fatalf("push: %d %s", rec.Code, lastPath)
	}
	if rec := do("GET", "/v2/", push[:len(push)-2]+"xx"); rec.Code != 401 {
		t.Fatalf("tampered: %d", rec.Code)
	}
	now = now.Add(time.Hour)
	if rec := do("GET", "/v2/", pull); rec.Code != 401 {
		t.Fatalf("expired: %d", rec.Code)
	}
	pull = s.Credentials(false, time.Minute).Password
	rec := do("GET", "/v2/_catalog?tags=true", pull)
	var cat struct {
		Repositories map[string][]string `json:"repositories"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cat); err != nil || strings.Join(cat.Repositories["acct/diffinery-runner"], ",") != "a,b" {
		t.Fatalf("catalog: %s", rec.Body)
	}

	path := filepath.Join(t.TempDir(), "auth.json")
	if err := s.AuthFile(path); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"registry.example.test"`) {
		t.Fatalf("auth file: %s", b)
	}
}
