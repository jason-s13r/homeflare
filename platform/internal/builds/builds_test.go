package builds

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/secrets"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// gitServer serves a fresh repository with one commit over smart HTTP.
func gitServer(t *testing.T) (url, sha, workdir string) {
	t.Helper()
	exe, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	work := filepath.Join(root, "work")
	git := func(dir string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=Ada", "GIT_COMMITTER_EMAIL=a@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	os.MkdirAll(filepath.Join(work, "app"), 0o755)
	git(work, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(work, "app", "wrangler.json"), []byte(`{"name":"hello"}`), 0o644)
	git(work, "add", ".")
	git(work, "commit", "-q", "-m", "First commit\n\nbody")
	sha = git(work, "rev-parse", "HEAD")
	git(root, "clone", "-q", "--bare", work, "repo.git")
	h := &cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(exe)), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"},
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL + "/repo.git", sha, work
}

func TestHead(t *testing.T) {
	url, sha, _ := gitServer(t)
	got, err := Head(context.Background(), nil, url, "main", "")
	if err != nil || got != sha {
		t.Fatalf("Head = %q, %v; want %s", got, err, sha)
	}
	if _, err := Head(context.Background(), nil, url, "nope", ""); err == nil {
		t.Fatal("missing branch: want error")
	}
	branches, def, err := Branches(context.Background(), nil, url, "")
	if err != nil || def != "main" || strings.Join(branches, ",") != "main" {
		t.Fatalf("Branches = %v, %q, %v", branches, def, err)
	}
}

func TestParseAdvertisement(t *testing.T) {
	sha := strings.Repeat("a", 40)
	body := "001e# service=git-upload-pack\n0000" +
		pkt(sha+" HEAD\x00multi_ack symref=HEAD:refs/heads/main\n") +
		pkt(sha+" refs/heads/main\n") + "0000"
	refs, head, err := parseAdvertisement(strings.NewReader(body))
	if err != nil || refs["refs/heads/main"] != sha || refs["HEAD"] != sha || head != "refs/heads/main" {
		t.Fatalf("refs = %v, head %q, %v", refs, head, err)
	}
}

func pkt(s string) string {
	return strings.ToLower(hexLen(len(s)+4)) + s
}

func hexLen(n int) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[n>>12&15], digits[n>>8&15], digits[n>>4&15], digits[n&15]})
}

func TestVerifyWebhook(t *testing.T) {
	body := []byte(`{"ref":"refs/heads/main"}`)
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))

	gh := http.Header{"X-Hub-Signature-256": {"sha256=" + sig}}
	if err := VerifyWebhook(gh, body, "s3cret"); err != nil {
		t.Errorf("github: %v", err)
	}
	if err := VerifyWebhook(gh, body, "other"); err == nil {
		t.Error("github with wrong secret: want error")
	}
	if err := VerifyWebhook(http.Header{"X-Forgejo-Signature": {sig}}, body, "s3cret"); err != nil {
		t.Errorf("forgejo: %v", err)
	}
	if err := VerifyWebhook(http.Header{"X-Gitlab-Token": {"s3cret"}}, body, "s3cret"); err != nil {
		t.Errorf("gitlab: %v", err)
	}
	if err := VerifyWebhook(http.Header{}, body, "s3cret"); err == nil {
		t.Error("unsigned: want error")
	}
}

func TestParsePush(t *testing.T) {
	p, err := ParsePush([]byte(`{"ref":"refs/heads/main","after":"abc","head_commit":{"id":"abc","message":"Fix it\n\nmore","author":{"name":"Ada"}}}`))
	if err != nil || p.Branch != "main" || p.Commit != "abc" || p.Author != "Ada" || !strings.HasPrefix(p.Message, "Fix it") {
		t.Fatalf("github push = %+v, %v", p, err)
	}
	p, _ = ParsePush([]byte(`{"ref":"refs/heads/main","after":"0000000000000000000000000000000000000000"}`))
	if !p.Deleted {
		t.Error("zero after: want deleted")
	}
	p, _ = ParsePush([]byte(`{"ref":"refs/heads/dev","checkout_sha":"def","commits":[{"id":"def","message":"GitLab","author":{"name":"Bo"}}]}`))
	if p.Branch != "dev" || p.Commit != "def" || p.Author != "Bo" {
		t.Errorf("gitlab push = %+v", p)
	}
}

func TestBuildEndToEnd(t *testing.T) {
	url, sha, _ := gitServer(t)
	_, file, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(file), "../../../deploy/builder/build.sh")

	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	st.Update(func(s *store.State) error {
		s.Account = store.Account{ID: "acct"}
		s.Users = []store.User{{ID: "u1"}}
		return nil
	})
	cipher, _ := secrets.New(secrets.GenerateKey())
	out := t.TempDir()
	svc := &Service{
		Store: st, Cipher: cipher, Runner: LocalRunner{Script: script}, Dir: t.TempDir(),
		APIURL: "http://homeflare.invalid/client/v4", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: time.Now, Timeout: time.Minute, Keep: 5,
	}
	// The deploy command checks its token while the build runs and records
	// what it was given.
	deploy := `pwd > ` + out + `/pwd; echo "$CLOUDFLARE_API_TOKEN" > ` + out + `/token; echo "$GREETING $WORKERS_CI_COMMIT_SHA" > ` + out + `/env`
	if _, err := svc.Connect("hello", "u1", ConfigInput{
		Repo: url, Branch: "main", RootDir: "app", BuildCommand: "test -f wrangler.json", DeployCommand: deploy,
		Vars: map[string]string{"GREETING": "it's me"},
	}); err != nil {
		t.Fatal(err)
	}
	b, err := svc.Trigger("hello", "manual", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var got store.Build
	for range 200 {
		got, _ = svc.Get("hello", b.ID)
		if got.FinishedOn != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	logText, _ := os.ReadFile(filepath.Join(svc.BuildDir(b.ID), "log"))
	if got.Status != "success" {
		t.Fatalf("build = %+v\nlog:\n%s", got, logText)
	}
	if got.Commit != sha || got.Author != "Ada" || got.Message != "First commit" {
		t.Errorf("commit = %q %q %q", got.Commit, got.Author, got.Message)
	}
	if pwd, _ := os.ReadFile(filepath.Join(out, "pwd")); !strings.HasSuffix(strings.TrimSpace(string(pwd)), "/src/app") {
		t.Errorf("deploy ran in %s", pwd)
	}
	if env, _ := os.ReadFile(filepath.Join(out, "env")); strings.TrimSpace(string(env)) != "it's me "+sha {
		t.Errorf("env = %q", env)
	}
	// The token worked during the build and is gone now.
	tok, _ := os.ReadFile(filepath.Join(out, "token"))
	st.View(func(s store.State) {
		if _, err := auth.Verify(s, strings.TrimSpace(string(tok)), time.Now()); err == nil {
			t.Error("deploy token still valid after the build")
		}
		if len(s.Tokens) != 0 {
			t.Errorf("tokens left: %d", len(s.Tokens))
		}
	})
	if _, err := os.Stat(filepath.Join(svc.BuildDir(b.ID), "env")); !os.IsNotExist(err) {
		t.Error("env file left behind")
	}
	if !strings.Contains(string(logText), "Build success") {
		t.Errorf("log:\n%s", logText)
	}
	// Polling sees the commit as built.
	if !svc.seen("hello", sha) {
		t.Error("seen = false after building the head commit")
	}
}

func TestBuildFailureAndClaim(t *testing.T) {
	url, _, _ := gitServer(t)
	_, file, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(file), "../../../deploy/builder/build.sh")
	st, _ := store.Open(filepath.Join(t.TempDir(), "state.json"))
	st.Update(func(s *store.State) error {
		s.Account = store.Account{ID: "acct"}
		s.Users = []store.User{{ID: "u1"}}
		return nil
	})
	cipher, _ := secrets.New(secrets.GenerateKey())
	svc := &Service{
		Store: st, Cipher: cipher, Runner: LocalRunner{Script: script}, Dir: t.TempDir(),
		APIURL: "http://x/client/v4", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: time.Now, Timeout: time.Minute, Keep: 5,
	}
	claims := make(chan error, 2)
	svc.Connect("hello", "u1", ConfigInput{Repo: url, Branch: "main", DeployCommand: "sleep 1; exit 3"})
	b, _ := svc.Trigger("hello", "manual", "", "", "")
	// While it runs, its token claims deployments for hello only.
	go func() {
		for range 100 {
			var tok string
			st.View(func(s store.State) {
				for _, x := range s.Builds {
					if x.ID == b.ID {
						tok = x.TokenID
					}
				}
			})
			if tok != "" {
				_, err := svc.Claim(tok, "other")
				claims <- err
				ref, err := svc.Claim(tok, "hello")
				if err == nil && (ref == nil || ref.Build != b.ID) {
					err = os.ErrInvalid
				}
				claims <- err
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		// Never running (the build failed at once): fail rather than block.
		claims <- errors.New("the build never had a token")
		claims <- errors.New("the build never had a token")
	}()
	if err := <-claims; err == nil {
		t.Error("claim for another Worker: want error")
	}
	if err := <-claims; err != nil {
		t.Errorf("claim for hello: %v", err)
	}
	for range 200 {
		got, _ := svc.Get("hello", b.ID)
		if got.FinishedOn != nil {
			if got.Status != "failure" || got.Error != "Exited with code 3." {
				t.Errorf("build = %+v", got)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("build didn't finish")
}

func TestConnectValidates(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "state.json"))
	cipher, _ := secrets.New(secrets.GenerateKey())
	svc := &Service{Store: st, Cipher: cipher, Now: time.Now}
	for _, in := range []ConfigInput{
		{Repo: "git@github.com:a/b.git"},
		{Repo: "https://user:pw@github.com/a/b.git"},
		{Repo: "https://github.com/a/b.git", RootDir: "../x"},
		{Repo: "https://github.com/a/b.git", Branch: "a..b"},
		{Repo: "https://github.com/a/b.git", Vars: map[string]string{"CLOUDFLARE_API_TOKEN": "x"}},
	} {
		if _, err := svc.Connect("app", "u", in); err == nil {
			t.Errorf("Connect(%+v): want error", in)
		}
	}
	tok := "ghp_x"
	g, err := svc.Connect("app", "u", ConfigInput{Repo: "https://github.com/a/b.git", Token: &tok})
	if err != nil || g.Branch != "main" || g.Token == nil || svc.token("app", g) != tok || svc.WebhookSecret("app", g) == "" {
		t.Fatalf("Connect = %+v, %v", g, err)
	}
	// Leaving the token out keeps it; the webhook secret stays the same.
	g2, _ := svc.Connect("app", "u", ConfigInput{Repo: "https://github.com/a/b.git", Branch: "dev"})
	if svc.token("app", g2) != tok || svc.WebhookSecret("app", g2) != svc.WebhookSecret("app", g) {
		t.Error("reconnect dropped the token or changed the webhook secret")
	}
}

func TestPodmanSpec(t *testing.T) {
	r := PodmanRunner{Image: "localhost/homeflare-builder:latest", Volume: "homeflare-builds",
		MountAt: "/builds", Cache: "homeflare-build-cache", Network: "homeflare", Memory: 4 << 30}
	got := r.spec("abc", "/builds/abc")
	if got.Name != "homeflare-build-abc" || got.Image != "localhost/homeflare-builder:latest" ||
		strings.Join(got.Command, " ") != "/builds/abc" || got.Env["HF_BUILD_DIR"] != "/builds/abc" ||
		got.Network != "homeflare" || got.Memory != 4<<30 || got.Label != "homeflare.build" {
		t.Errorf("spec: %+v", got)
	}
	if len(got.Volumes) != 2 || got.Volumes[0].Source != "homeflare-builds" || got.Volumes[0].Dest != "/builds" ||
		strings.Join(got.Volumes[0].Options, ",") != "z" || got.Volumes[1].Dest != "/cache" {
		t.Errorf("volumes: %+v", got.Volumes)
	}
}
