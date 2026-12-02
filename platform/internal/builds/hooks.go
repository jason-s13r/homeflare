package builds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Creating the push webhook on the git host through the Worker's git
// account, so pushes arrive without setting it up by hand.

var ErrNoAccount = errors.New("the repository isn't from a connected git account: set up the webhook by hand with the URL and secret")

// repoPath is "owner/repo" from a clone URL on the account's server.
func repoPath(a store.GitAccount, repo string) (string, error) {
	u, err := url.Parse(repo)
	if err != nil {
		return "", err
	}
	base, err := url.Parse(a.BaseURL)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(u.Host, base.Host) {
		return "", fmt.Errorf("%s isn't on %s", repo, a.BaseURL)
	}
	p := strings.TrimPrefix(u.Path, strings.TrimRight(base.Path, "/"))
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	if strings.Count(p, "/") < 1 {
		return "", fmt.Errorf("can't tell the repository from %s", repo)
	}
	return p, nil
}

func hookPath(a store.GitAccount, path string) string {
	if a.Provider == GitLab {
		return "/projects/" + url.PathEscape(path) + "/hooks"
	}
	return "/repos/" + path + "/hooks"
}

// SetupWebhook creates (or recreates) the app's push webhook on the git
// host, sending to hookURL with the app's webhook secret.
func (s *Service) SetupWebhook(ctx context.Context, app, hookURL string) (store.GitConfig, error) {
	g, err := s.config(app)
	if err != nil {
		return g, err
	}
	if g.AccountID == "" {
		return g, ErrNoAccount
	}
	acct, token, err := s.account(g.AccountID)
	if err != nil {
		return g, err
	}
	path, err := repoPath(acct, g.Repo)
	if err != nil {
		return g, err
	}
	if g.WebhookID != "" {
		_ = s.deleteHook(ctx, acct, token, path, g.WebhookID) // replaced below
	}
	secret := s.WebhookSecret(app, g)
	var body any
	switch acct.Provider {
	case GitHub:
		body = map[string]any{"name": "web", "active": true, "events": []string{"push"},
			"config": map[string]string{"url": hookURL, "content_type": "json", "secret": secret, "insecure_ssl": "0"}}
	case GitLab:
		body = map[string]any{"url": hookURL, "token": secret, "push_events": true,
			"push_events_branch_filter": g.Branch, "enable_ssl_verification": true}
	default: // Forgejo and Gitea both take the "gitea" type
		body = map[string]any{"type": "gitea", "active": true, "events": []string{"push"}, "branch_filter": g.Branch,
			"config": map[string]string{"url": hookURL, "content_type": "json", "secret": secret}}
	}
	var created struct {
		ID json.Number `json:"id"`
	}
	if _, err := s.call(ctx, acct, token, http.MethodPost, hookPath(acct, path), body, &created); err != nil {
		return g, fmt.Errorf("create the webhook on %s: %w", path, err)
	}
	err = s.Store.Update(func(st *store.State) error {
		if a := st.FindApp(app); a != nil && a.Git != nil {
			a.Git.WebhookID, a.Git.WebhookURL = created.ID.String(), hookURL
			g = *a.Git
		}
		return nil
	})
	return g, err
}

func (s *Service) deleteHook(ctx context.Context, a store.GitAccount, token, path, id string) error {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return fmt.Errorf("bad webhook id %q", id)
	}
	_, err := s.call(ctx, a, token, http.MethodDelete, hookPath(a, path)+"/"+id, nil, nil)
	return err
}

// RemoveWebhook deletes the webhook Homeflare created, if any. Errors are
// returned but the record is cleared either way.
func (s *Service) RemoveWebhook(ctx context.Context, app string) error {
	var g *store.GitConfig
	s.Store.View(func(st store.State) {
		if a := st.FindApp(app); a != nil && a.Git != nil {
			c := *a.Git
			g = &c
		}
	})
	if g == nil || g.WebhookID == "" || g.AccountID == "" {
		return nil
	}
	_ = s.Store.Update(func(st *store.State) error {
		if a := st.FindApp(app); a != nil && a.Git != nil {
			a.Git.WebhookID, a.Git.WebhookURL = "", ""
		}
		return nil
	})
	acct, token, err := s.account(g.AccountID)
	if err != nil {
		return err
	}
	path, err := repoPath(acct, g.Repo)
	if err != nil {
		return err
	}
	return s.deleteHook(ctx, acct, token, path, g.WebhookID)
}
