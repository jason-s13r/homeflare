// Package builds deploys Workers from git: a push (webhook), a poll or a
// button starts a build, which clones the repository, installs dependencies,
// runs the build command and then the deploy command (`npx wrangler deploy`
// by default) against this Homeflare with a token that lasts as long as the
// build. The deployment that token makes is linked to the build's commit.
package builds

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/secrets"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

var (
	ErrNotConnected = errors.New("this Worker isn't connected to a git repository")
	ErrNotFound     = errors.New("build not found")
)

// DefaultDeployCommand is what Cloudflare's Workers Builds runs too.
const DefaultDeployCommand = "npx wrangler deploy"

type Service struct {
	Store     *store.Store
	Cipher    *secrets.Cipher
	Runner    Runner
	Dir       string // build directories, <Dir>/<id>, also where the runner sees them
	APIURL    string // the Cloudflare-compatible API as builds reach it, ending in /client/v4
	HTTP      *http.Client
	Log       *slog.Logger
	Now       func() time.Time
	PollEvery time.Duration // 0 turns polling off
	Timeout   time.Duration // per build
	Keep      int           // builds kept per app

	mu      sync.Mutex
	running map[string]*active // app -> its current build
}

type active struct {
	id     string
	cancel context.CancelFunc
}

// ConfigInput is what the Dashboard and API send to connect a repository.
type ConfigInput struct {
	Repo          string            `json:"repo"`
	Branch        string            `json:"branch"`
	RootDir       string            `json:"root_dir"`
	BuildCommand  string            `json:"build_command"`
	DeployCommand string            `json:"deploy_command"`
	OutputDir     string            `json:"output_dir"`
	Vars          map[string]string `json:"vars"`
	Poll          bool              `json:"poll"`
	// Token: nil keeps the current one, "" removes it.
	Token *string `json:"token"`
	// AccountID picks the repository from a connected git account, whose
	// token is then used.
	AccountID string `json:"account_id"`
}

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validate(in *ConfigInput) error {
	in.Repo = strings.TrimSpace(in.Repo)
	in.Branch = strings.TrimSpace(in.Branch)
	in.RootDir = strings.Trim(strings.TrimSpace(in.RootDir), "/")
	if in.RootDir == "." {
		in.RootDir = ""
	}
	if err := CheckRepoURL(in.Repo); err != nil {
		return err
	}
	if in.Branch == "" {
		in.Branch = "main"
	}
	if strings.ContainsAny(in.Branch, " ~^:?*[\\") || strings.Contains(in.Branch, "..") {
		return fmt.Errorf("%q isn't a valid branch name", in.Branch)
	}
	if slices.Contains(strings.Split(in.RootDir, "/"), "..") {
		return fmt.Errorf("the root directory must be inside the repository")
	}
	in.OutputDir = strings.TrimSpace(in.OutputDir)
	if in.OutputDir != "" {
		in.OutputDir = path.Clean(strings.TrimPrefix(in.OutputDir, "/"))
		if in.OutputDir == ".." || strings.HasPrefix(in.OutputDir, "../") {
			return fmt.Errorf("the output directory must be inside the root directory")
		}
	}
	for k := range in.Vars {
		if !varName.MatchString(k) {
			return fmt.Errorf("build variable %q: use letters, digits and underscores", k)
		}
		if strings.HasPrefix(k, "HF_") || strings.HasPrefix(k, "CLOUDFLARE_") || strings.HasPrefix(k, "WORKERS_CI") {
			return fmt.Errorf("build variable %q: names starting HF_, CLOUDFLARE_ or WORKERS_CI are set by Homeflare", k)
		}
	}
	return nil
}

// Connect sets (or changes) an app's repository. The app needn't have been
// deployed yet.
func (s *Service) Connect(app, userID string, in ConfigInput) (store.GitConfig, error) {
	if err := validate(&in); err != nil {
		return store.GitConfig{}, err
	}
	if in.AccountID != "" {
		if _, _, err := s.account(in.AccountID); err != nil {
			return store.GitConfig{}, err
		}
	}
	now := s.Now()
	var out store.GitConfig
	err := s.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil {
			st.Apps = append(st.Apps, store.App{Name: app, CreatedOn: now, ModifiedOn: now})
			a = &st.Apps[len(st.Apps)-1]
		}
		g := store.GitConfig{}
		if a.Git != nil {
			g = *a.Git
		} else {
			g.WebhookSecret = store.Secret{Ciphertext: s.Cipher.Seal(app, "git:webhook", auth.NewSecret()), ModifiedOn: now}
		}
		g.Repo, g.Branch, g.RootDir = in.Repo, in.Branch, in.RootDir
		g.BuildCommand, g.DeployCommand = strings.TrimSpace(in.BuildCommand), strings.TrimSpace(in.DeployCommand)
		g.OutputDir = in.OutputDir
		g.Vars, g.Poll, g.UserID, g.ModifiedOn = in.Vars, in.Poll, userID, now
		g.AccountID = in.AccountID
		if in.AccountID != "" && in.Token == nil {
			g.Token = nil // the account's token is used
		}
		if in.Token != nil {
			if *in.Token == "" {
				g.Token = nil
			} else {
				g.Token = &store.Secret{Ciphertext: s.Cipher.Seal(app, "git:token", strings.TrimSpace(*in.Token)), ModifiedOn: now}
			}
		}
		a.Git = &g
		out = g
		return nil
	})
	return out, err
}

// Disconnect removes the repository; builds and deployments stay.
func (s *Service) Disconnect(app string) error {
	return s.Store.Update(func(st *store.State) error {
		a := st.FindApp(app)
		if a == nil || a.Git == nil {
			return ErrNotConnected
		}
		a.Git = nil
		return nil
	})
}

// WebhookSecret is the shared secret for push webhooks.
func (s *Service) WebhookSecret(app string, g store.GitConfig) string {
	v, _ := s.Cipher.Open(app, "git:webhook", g.WebhookSecret.Ciphertext)
	return v
}

func (s *Service) token(app string, g store.GitConfig) string {
	if g.Token == nil {
		if g.AccountID != "" {
			t, err := s.CloneToken(g.AccountID)
			if err != nil {
				s.Log.Warn("git account token", "app", app, "err", err)
			}
			return t
		}
		return ""
	}
	v, _ := s.Cipher.Open(app, "git:token", g.Token.Ciphertext)
	return v
}

// ErrArchived: archived Workers don't build.
var ErrArchived = errors.New("the Worker is archived: unarchive it to build")

func (s *Service) config(app string) (store.GitConfig, error) {
	var g *store.GitConfig
	archived := false
	s.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil && a.Git != nil {
			archived = a.Archived
			c := *a.Git
			g = &c
		}
	})
	if g == nil {
		return store.GitConfig{}, ErrNotConnected
	}
	if archived {
		return *g, ErrArchived
	}
	return *g, nil
}

// SavedToken is the Worker's clone token, if repo is its repository.
func (s *Service) SavedToken(app, repo string) string {
	g, err := s.config(app)
	if err != nil || g.Repo != repo {
		return ""
	}
	return s.token(app, g)
}

// Head looks up the branch's latest commit.
func (s *Service) Head(ctx context.Context, app string) (string, error) {
	g, err := s.config(app)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return Head(ctx, s.HTTP, g.Repo, g.Branch, s.token(app, g))
}

// Trigger queues a build of the configured branch. commit may be empty (the
// branch's tip at clone time).
func (s *Service) Trigger(app, trigger, commit, author, message string) (store.Build, error) {
	g, err := s.config(app)
	if err != nil {
		return store.Build{}, err
	}
	b := store.Build{
		ID: auth.NewID(), App: app, Trigger: trigger, Branch: g.Branch,
		Commit: commit, Author: author, Message: firstLine(message),
		Status: "queued", CreatedOn: s.Now(),
	}
	if err := s.Store.Update(func(st *store.State) error {
		st.Builds = append(st.Builds, b)
		return nil
	}); err != nil {
		return store.Build{}, err
	}
	s.Log.Info("build queued", "app", app, "build", b.ID, "trigger", trigger, "commit", short(commit))
	s.kick(app)
	return b, nil
}

// kick starts the app's build loop unless one is running; the loop picks up
// whatever is queued.
func (s *Service) kick(app string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = map[string]*active{}
	}
	if _, ok := s.running[app]; ok {
		return
	}
	s.running[app] = &active{}
	go s.loop(app)
}

// loop builds the newest queued build for app; older queued builds are
// canceled, since a newer commit replaces them.
func (s *Service) loop(app string) {
	for {
		var next *store.Build
		_ = s.Store.Update(func(st *store.State) error {
			for i := len(st.Builds) - 1; i >= 0; i-- {
				b := &st.Builds[i]
				if b.App != app || b.Status != "queued" {
					continue
				}
				if next == nil {
					c := *b
					next = &c
					continue
				}
				now := s.Now()
				b.Status, b.Error, b.FinishedOn = "canceled", "A newer build replaced it.", &now
			}
			return nil
		})
		if next == nil {
			s.mu.Lock()
			delete(s.running, app)
			s.mu.Unlock()
			return
		}
		s.run(*next)
	}
}

// Forget cancels the app's builds and removes their logs, for a deleted
// Worker. The store entries go with the app.
func (s *Service) Forget(app string) {
	if s == nil {
		return
	}
	for _, b := range s.List(app) {
		if b.FinishedOn == nil {
			_ = s.Cancel(app, b.ID)
		}
		_ = os.RemoveAll(s.BuildDir(b.ID))
	}
}

// Cancel stops a running build or drops a queued one.
func (s *Service) Cancel(app, id string) error {
	found := false
	err := s.Store.Update(func(st *store.State) error {
		for i := range st.Builds {
			b := &st.Builds[i]
			if b.App == app && b.ID == id {
				found = true
				if b.Status == "queued" {
					now := s.Now()
					b.Status, b.FinishedOn = "canceled", &now
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	s.mu.Lock()
	if a := s.running[app]; a != nil && a.id == id && a.cancel != nil {
		a.cancel()
	}
	s.mu.Unlock()
	return nil
}

func (s *Service) update(id string, fn func(*store.Build)) {
	err := s.Store.Update(func(st *store.State) error {
		for i := range st.Builds {
			if st.Builds[i].ID == id {
				fn(&st.Builds[i])
			}
		}
		return nil
	})
	if err != nil {
		s.Log.Error("record build", "build", id, "err", err)
	}
}

// BuildDir is where a build's log and results live.
func (s *Service) BuildDir(id string) string { return filepath.Join(s.Dir, id) }

func (s *Service) run(b store.Build) {
	log := s.Log.With("app", b.App, "build", b.ID)
	ctx, cancel := context.WithTimeout(context.Background(), s.Timeout)
	defer cancel()
	s.mu.Lock()
	s.running[b.App] = &active{id: b.ID, cancel: cancel}
	s.mu.Unlock()

	now := s.Now()
	fail := func(msg string) {
		end := s.Now()
		s.update(b.ID, func(x *store.Build) { x.Status, x.Error, x.FinishedOn = "failure", msg, &end })
		log.Warn("build failed", "err", msg)
	}
	g, err := s.config(b.App)
	if err != nil {
		fail(err.Error())
		return
	}
	dir := s.BuildDir(b.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fail(err.Error())
		return
	}
	secret, tokenID, err := s.createToken(b, g)
	if err != nil {
		fail("create the deploy token: " + err.Error())
		return
	}
	defer s.deleteToken(tokenID)
	s.update(b.ID, func(x *store.Build) { x.Status, x.StartedOn, x.TokenID = "running", &now, tokenID })

	var account string
	s.Store.View(func(st store.State) { account = st.Account.ID })
	env := map[string]string{
		"HF_BUILD_ID": b.ID, "HF_REPO": g.Repo, "HF_BRANCH": b.Branch, "HF_COMMIT": b.Commit,
		"HF_APP": b.App, "HF_ROOT_DIR": g.RootDir, "HF_BUILD_COMMAND": g.BuildCommand, "HF_DEPLOY_COMMAND": g.DeployCommand,
		"HF_OUTPUT_DIR":           g.OutputDir,
		"HF_GIT_TOKEN":            s.token(b.App, g),
		"CLOUDFLARE_API_BASE_URL": s.APIURL, "CLOUDFLARE_API_TOKEN": secret, "CLOUDFLARE_ACCOUNT_ID": account,
	}
	for k, v := range g.Vars {
		env[k] = v
	}
	header := fmt.Sprintf("Homeflare build %s for %s (%s, %s)\n", b.ID, b.App, b.Trigger, b.Branch)
	if err := os.WriteFile(filepath.Join(dir, "log"), []byte(header), 0o600); err != nil {
		fail(err.Error())
		return
	}
	if err := os.WriteFile(filepath.Join(dir, "env"), []byte(shellEnv(env)), 0o600); err != nil {
		fail(err.Error())
		return
	}
	log.Info("build started")
	runErr := s.Runner.Run(ctx, b.ID, dir)
	_ = os.Remove(filepath.Join(dir, "env"))

	end := s.Now()
	sha, author, subject := readCommit(dir)
	status, msg := "success", ""
	code, haveStatus := readStatus(dir)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		status, msg = "failure", fmt.Sprintf("The build took longer than %s.", s.Timeout)
	case errors.Is(ctx.Err(), context.Canceled):
		status, msg = "canceled", "Canceled."
	case runErr != nil:
		status, msg = "failure", "The builder couldn't run: "+runErr.Error()
	case !haveStatus:
		status, msg = "failure", "The builder exited without a result. Check `journalctl --user -u homeflare-build-"+b.ID+"` and that the homeflare-builder image is built."
	case code != 0:
		status, msg = "failure", fmt.Sprintf("Exited with code %d.", code)
	}
	s.update(b.ID, func(x *store.Build) {
		x.Status, x.Error, x.FinishedOn, x.TokenID = status, msg, &end, ""
		if sha != "" {
			x.Commit, x.Author, x.Message = sha, author, subject
		}
	})
	s.appendLog(b.ID, fmt.Sprintf("\nBuild %s after %s.\n", status, end.Sub(now).Round(time.Second)))
	log.Info("build finished", "status", status, "err", msg)
	s.prune(b.App)
}

func (s *Service) appendLog(id, text string) {
	f, err := os.OpenFile(filepath.Join(s.BuildDir(id), "log"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(text)
	f.Close()
}

// The deploy token can do what `wrangler deploy` needs, for this Worker's
// owner, and expires shortly after the build's timeout.
var DeployGroups = []string{
	"a1b6f3c0e1d24f7f9a2b3c4d5e6f7001", // User Details Read
	"a1b6f3c0e1d24f7f9a2b3c4d5e6f7006", // Workers Scripts Write
	"a1b6f3c0e1d24f7f9a2b3c4d5e6f7009", // D1 Write
	"a1b6f3c0e1d24f7f9a2b3c4d5e6f700b", // Workers R2 Storage Write
	"a1b6f3c0e1d24f7f9a2b3c4d5e6f700d", // Workers KV Storage Write
	"a1b6f3c0e1d24f7f9a2b3c4d5e6f700f", // Queues Write
}

func (s *Service) createToken(b store.Build, g store.GitConfig) (secret, id string, err error) {
	secret = auth.NewSecret()
	id = auth.NewID()
	now := s.Now()
	exp := now.Add(s.Timeout + 10*time.Minute)
	err = s.Store.Update(func(st *store.State) error {
		user := g.UserID
		if !slices.ContainsFunc(st.Users, func(u store.User) bool { return u.ID == user }) {
			if len(st.Users) == 0 {
				return errors.New("no users")
			}
			user = st.Users[0].ID
		}
		var groups []store.PermissionRef
		for _, gid := range DeployGroups {
			groups = append(groups, store.PermissionRef{ID: gid})
		}
		st.Tokens = append(st.Tokens, store.Token{
			ID: id, UserID: user, Name: store.BuildTokenPrefix + b.ID + " (" + b.App + ")", Hash: auth.Hash(secret), Status: "active",
			IssuedOn: now, ModifiedOn: now, ExpiresOn: &exp,
			Policies: []store.Policy{{
				ID: auth.NewID(), Effect: "allow", PermissionGroups: groups,
				Resources: map[string]string{"com.cloudflare.api.account." + st.Account.ID: "*", "com.cloudflare.api.user." + user: "*"},
			}},
		})
		return nil
	})
	return secret, id, err
}

func (s *Service) deleteToken(id string) {
	err := s.Store.Update(func(st *store.State) error {
		st.Tokens = slices.DeleteFunc(st.Tokens, func(t store.Token) bool { return t.ID == id })
		return nil
	})
	if err != nil {
		s.Log.Error("delete build token", "token", id, "err", err)
	}
}

// Claim is called when a script upload arrives with tokenID. If the token
// belongs to a running build, it returns the git reference for the
// deployment; uploads for another Worker are refused, since the build
// is for one Worker.
func (s *Service) Claim(tokenID, app string) (*store.GitRef, error) {
	if s == nil || tokenID == "" {
		return nil, nil
	}
	var b *store.Build
	s.Store.View(func(st store.State) {
		for i := range st.Builds {
			if st.Builds[i].TokenID == tokenID && st.Builds[i].Status == "running" {
				c := st.Builds[i]
				b = &c
			}
		}
	})
	if b == nil {
		return nil, nil
	}
	if b.App != app {
		return nil, fmt.Errorf("this build deploys the Worker %q, but the Wrangler config's name is %q: set \"name\": %q in it, or connect the repository to %q instead", b.App, app, b.App, app)
	}
	ref := &store.GitRef{Build: b.ID, Branch: b.Branch, Commit: b.Commit, Message: b.Message}
	if sha, _, subject := readCommit(s.BuildDir(b.ID)); sha != "" {
		ref.Commit, ref.Message = sha, subject
	}
	return ref, nil
}

// Deployed records the deployment a build made.
func (s *Service) Deployed(buildID, deployment string) {
	if s == nil {
		return
	}
	s.update(buildID, func(x *store.Build) { x.Deployment = deployment })
}

// List is the app's builds, newest first.
func (s *Service) List(app string) []store.Build {
	var out []store.Build
	s.Store.View(func(st store.State) {
		for _, b := range st.Builds {
			if b.App == app {
				b.TokenID = ""
				out = append(out, b)
			}
		}
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedOn.After(out[j].CreatedOn) })
	return out
}

// Get finds one build.
func (s *Service) Get(app, id string) (store.Build, error) {
	for _, b := range s.List(app) {
		if b.ID == id {
			return b, nil
		}
	}
	return store.Build{}, ErrNotFound
}

// prune keeps the newest Keep finished builds per app.
func (s *Service) prune(app string) {
	var drop []string
	_ = s.Store.Update(func(st *store.State) error {
		n := 0
		keep := make([]store.Build, 0, len(st.Builds))
		for i := len(st.Builds) - 1; i >= 0; i-- {
			b := st.Builds[i]
			if b.App == app {
				n++
				if n > s.Keep && b.FinishedOn != nil {
					drop = append(drop, b.ID)
					continue
				}
			}
			keep = append(keep, b)
		}
		slices.Reverse(keep)
		st.Builds = keep
		return nil
	})
	for _, id := range drop {
		_ = os.RemoveAll(s.BuildDir(id))
	}
}

// Run recovers from a restart (builds that were running are failed, their
// tokens removed, queued ones restarted) and polls branches.
func (s *Service) Run(ctx context.Context) {
	var queued []string
	var tokens []string
	now := s.Now()
	_ = s.Store.Update(func(st *store.State) error {
		for i := range st.Builds {
			b := &st.Builds[i]
			switch b.Status {
			case "running":
				if b.TokenID != "" {
					tokens = append(tokens, b.TokenID)
				}
				b.Status, b.Error, b.FinishedOn, b.TokenID = "failure", "The platform restarted during the build.", &now, ""
			case "queued":
				queued = append(queued, b.App)
			}
		}
		return nil
	})
	for _, t := range tokens {
		s.deleteToken(t)
	}
	for _, app := range queued {
		s.kick(app)
	}
	if s.PollEvery <= 0 {
		return
	}
	t := time.NewTicker(s.PollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.poll(ctx)
		}
	}
}

func (s *Service) poll(ctx context.Context) {
	var apps []string
	s.Store.View(func(st store.State) {
		for _, a := range st.Apps {
			if a.Git != nil && a.Git.Poll && !a.Archived {
				apps = append(apps, a.Name)
			}
		}
	})
	for _, app := range apps {
		sha, err := s.Head(ctx, app)
		if err != nil {
			s.Log.Warn("poll git branch", "app", app, "err", err)
			continue
		}
		if s.seen(app, sha) {
			continue
		}
		if _, err := s.Trigger(app, "poll", sha, "", ""); err != nil {
			s.Log.Warn("queue build", "app", app, "err", err)
		}
	}
}

// seen reports whether a build of sha exists for the app's branch.
func (s *Service) seen(app, sha string) bool {
	g, err := s.config(app)
	if err != nil {
		return true
	}
	for _, b := range s.List(app) {
		if b.Branch == g.Branch && b.Commit == sha {
			return true
		}
	}
	return false
}

// shellEnv writes KEY='value' lines for the build script to source.
func shellEnv(env map[string]string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString(k + "='" + strings.ReplaceAll(env[k], "'", `'\''`) + "'\n")
	}
	return sb.String()
}

func readCommit(dir string) (sha, author, subject string) {
	b, err := os.ReadFile(filepath.Join(dir, "commit"))
	if err != nil {
		return "", "", ""
	}
	lines := strings.SplitN(strings.TrimRight(string(b), "\n"), "\n", 3)
	for len(lines) < 3 {
		lines = append(lines, "")
	}
	return lines[0], lines[1], lines[2]
}

func readStatus(dir string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return n, err == nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
