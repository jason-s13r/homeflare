package builds

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/secrets"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

func accountService(t *testing.T) *Service {
	st, _ := store.Open(filepath.Join(t.TempDir(), "state.json"))
	cipher, _ := secrets.New(secrets.GenerateKey())
	return &Service{Store: st, Cipher: cipher, Now: time.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// fakeHost answers /user and the repository list the way each provider does,
// checking the token is sent the provider's way.
func fakeHost(t *testing.T, provider string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := map[string]string{GitHub: "Bearer tok", Forgejo: "token tok", GitLab: "tok"}[provider]
		got := r.Header.Get("Authorization")
		if provider == GitLab {
			got = r.Header.Get("PRIVATE-TOKEN")
		}
		if got != auth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		p := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v1"), "/api/v4")
		switch {
		case p == "/user" && provider == GitLab:
			json.NewEncoder(w).Encode(map[string]string{"username": "jason"})
		case p == "/user":
			json.NewEncoder(w).Encode(map[string]string{"login": "jason"})
		case provider == GitHub && p == "/user/repos":
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("Link", `<x?page=2>; rel="next"`)
				json.NewEncoder(w).Encode([]map[string]any{{"full_name": "jason/old", "clone_url": "https://github.com/jason/old.git", "default_branch": "main", "pushed_at": "2025-01-01T00:00:00Z"}})
				return
			}
			json.NewEncoder(w).Encode([]map[string]any{{"full_name": "jason/new", "clone_url": "https://github.com/jason/new.git", "default_branch": "trunk", "private": true, "pushed_at": "2026-11-01T00:00:00Z"}})
		case provider == Forgejo && p == "/user/repos":
			json.NewEncoder(w).Encode([]map[string]any{{"full_name": "jason/tessera", "clone_url": "https://git.example.com/jason/tessera.git", "default_branch": "main", "private": true, "updated_at": "2026-11-01T00:00:00Z"}})
		case provider == GitLab && p == "/projects":
			json.NewEncoder(w).Encode([]map[string]any{{"path_with_namespace": "jason/app", "http_url_to_repo": "https://gitlab.com/jason/app.git", "default_branch": "main", "visibility": "private", "last_activity_at": "2026-11-01T00:00:00Z"}})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestAccounts(t *testing.T) {
	ctx := context.Background()
	for _, provider := range []string{GitHub, Forgejo, GitLab} {
		t.Run(provider, func(t *testing.T) {
			srv := fakeHost(t, provider)
			defer srv.Close()
			s := accountService(t)
			base := srv.URL
			if provider == GitHub {
				old := githubAPI
				githubAPI, base = srv.URL, ""
				defer func() { githubAPI = old }()
			}
			if _, err := s.AddAccount(ctx, AccountInput{Provider: provider, BaseURL: base, Token: "wrong"}); err == nil {
				t.Fatal("bad token: want error")
			}
			a, err := s.AddAccount(ctx, AccountInput{Provider: provider, BaseURL: base, Token: "tok"})
			if err != nil || a.Login != "jason" {
				t.Fatalf("AddAccount = %+v, %v", a, err)
			}
			if _, err := s.AddAccount(ctx, AccountInput{Provider: provider, BaseURL: base, Token: "tok"}); err == nil {
				t.Error("same account twice: want error")
			}
			repos, err := s.Repos(ctx, a.ID)
			if err != nil || len(repos) == 0 || !repos[0].Private {
				t.Fatalf("Repos = %+v, %v", repos, err)
			}
			if provider == GitHub && (len(repos) != 2 || repos[0].FullName != "jason/new" || repos[0].DefaultBranch != "trunk") {
				t.Errorf("GitHub repos (two pages, newest first) = %+v", repos)
			}
			tok, _ := s.CloneToken(a.ID)
			want := map[string]string{GitHub: "tok", Forgejo: "tok", GitLab: "jason:tok"}[provider]
			if tok != want {
				t.Errorf("CloneToken = %q, want %q", tok, want)
			}

			// A Worker using the account keeps it from being removed, and
			// builds with its token.
			if _, err := s.Connect("app", "u", ConfigInput{Repo: repos[0].CloneURL, AccountID: a.ID}); err != nil {
				t.Fatal(err)
			}
			g, _ := s.config("app")
			if s.token("app", g) != want {
				t.Errorf("build token = %q", s.token("app", g))
			}
			if err := s.RemoveAccount(a.ID); err == nil || !strings.Contains(err.Error(), "app") {
				t.Errorf("RemoveAccount while used = %v", err)
			}
			s.Disconnect("app")
			if err := s.RemoveAccount(a.ID); err != nil {
				t.Errorf("RemoveAccount = %v", err)
			}
		})
	}
}

func TestNormalizeBase(t *testing.T) {
	for _, c := range []struct{ provider, in, want string }{
		{GitHub, "", "https://github.com"},
		{GitLab, "", "https://gitlab.com"},
		{Forgejo, "https://git.example.com/", "https://git.example.com"},
		{Forgejo, "", ""},
		{Forgejo, "ftp://x", ""},
		{"svn", "", ""},
	} {
		got, err := normalizeBase(c.provider, c.in)
		if got != c.want || (c.want == "") != (err != nil) {
			t.Errorf("normalizeBase(%s, %q) = %q, %v", c.provider, c.in, got, err)
		}
	}
}
