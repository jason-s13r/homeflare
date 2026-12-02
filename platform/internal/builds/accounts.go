package builds

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// Git accounts: a token for GitHub, a Forgejo/Gitea server or GitLab, used to
// list repositories to pick from and to clone the picked one.

const (
	GitHub  = "github"
	Forgejo = "forgejo" // Forgejo and Gitea share an API
	GitLab  = "gitlab"
)

var ErrAccountNotFound = errors.New("git account not found")

// Repo is a repository as the picker shows it.
type Repo struct {
	FullName      string    `json:"full_name"`
	CloneURL      string    `json:"clone_url"`
	HTMLURL       string    `json:"html_url"`
	DefaultBranch string    `json:"default_branch"`
	Private       bool      `json:"private"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// AccountInput connects an account.
type AccountInput struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url"` // empty for github.com and gitlab.com
	Token    string `json:"token"`
}

func normalizeBase(provider, base string) (string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	switch provider {
	case GitHub:
		if base == "" || base == "https://github.com" {
			return "https://github.com", nil
		}
		return "", errors.New("GitHub Enterprise isn't supported yet; use github.com")
	case GitLab:
		if base == "" {
			return "https://gitlab.com", nil
		}
	case Forgejo:
		if base == "" {
			return "", errors.New("enter the Forgejo or Gitea server's address, like https://git.example.com")
		}
	default:
		return "", fmt.Errorf("provider must be %s, %s or %s", GitHub, Forgejo, GitLab)
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%q isn't a server address like https://git.example.com", base)
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), nil
}

// AddAccount checks the token with the provider and saves the account.
func (s *Service) AddAccount(ctx context.Context, in AccountInput) (store.GitAccount, error) {
	base, err := normalizeBase(in.Provider, in.BaseURL)
	if err != nil {
		return store.GitAccount{}, err
	}
	token := strings.TrimSpace(in.Token)
	if token == "" {
		return store.GitAccount{}, errors.New("enter an access token")
	}
	acct := store.GitAccount{ID: auth.NewID(), Provider: in.Provider, BaseURL: base, CreatedOn: s.Now()}
	login, err := s.whoami(ctx, acct, token)
	if err != nil {
		return store.GitAccount{}, err
	}
	acct.Login = login
	acct.Token = store.Secret{Ciphertext: s.Cipher.Seal("", "git-account:"+acct.ID, token), ModifiedOn: acct.CreatedOn}
	err = s.Store.Update(func(st *store.State) error {
		for _, a := range st.GitAccounts {
			if a.Provider == acct.Provider && a.BaseURL == acct.BaseURL && a.Login == acct.Login {
				return fmt.Errorf("%s on %s is already connected; remove it first to change its token", login, base)
			}
		}
		st.GitAccounts = append(st.GitAccounts, acct)
		return nil
	})
	return acct, err
}

// Accounts lists the connected accounts.
func (s *Service) Accounts() []store.GitAccount {
	var out []store.GitAccount
	s.Store.View(func(st store.State) { out = st.GitAccounts })
	return out
}

func (s *Service) account(id string) (store.GitAccount, string, error) {
	var acct *store.GitAccount
	s.Store.View(func(st store.State) {
		for _, a := range st.GitAccounts {
			if a.ID == id {
				c := a
				acct = &c
			}
		}
	})
	if acct == nil {
		return store.GitAccount{}, "", ErrAccountNotFound
	}
	token, err := s.Cipher.Open("", "git-account:"+acct.ID, acct.Token.Ciphertext)
	return *acct, token, err
}

// RemoveAccount deletes an account no Worker builds with.
func (s *Service) RemoveAccount(id string) error {
	return s.Store.Update(func(st *store.State) error {
		var users []string
		for _, a := range st.Apps {
			if a.Git != nil && a.Git.AccountID == id {
				users = append(users, a.Name)
			}
		}
		if len(users) > 0 {
			return fmt.Errorf("Workers build with this account: %s. Connect them another way first", strings.Join(users, ", "))
		}
		n := len(st.GitAccounts)
		st.GitAccounts = slices.DeleteFunc(st.GitAccounts, func(a store.GitAccount) bool { return a.ID == id })
		if len(st.GitAccounts) == n {
			return ErrAccountNotFound
		}
		return nil
	})
}

// CloneToken is what an account's token looks like to git over https:
// GitLab wants the username alongside it.
func (s *Service) CloneToken(id string) (string, error) {
	acct, token, err := s.account(id)
	if err != nil {
		return "", err
	}
	if acct.Provider == GitLab {
		return acct.Login + ":" + token, nil
	}
	return token, nil
}

// githubAPI is GitHub's API (tests replace it).
var githubAPI = "https://api.github.com"

func apiBase(a store.GitAccount) string {
	switch a.Provider {
	case GitHub:
		return githubAPI
	case GitLab:
		return a.BaseURL + "/api/v4"
	default:
		return a.BaseURL + "/api/v1"
	}
}

func (s *Service) api(ctx context.Context, a store.GitAccount, token, path string, out any) (http.Header, error) {
	return s.call(ctx, a, token, http.MethodGet, path, nil, out)
}

func (s *Service) call(ctx context.Context, a store.GitAccount, token, method, path string, body, out any) (http.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, apiBase(a)+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch a.Provider {
	case GitHub:
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	case GitLab:
		req.Header.Set("PRIVATE-TOKEN", token)
	default:
		req.Header.Set("Authorization", "token "+token)
	}
	req.Header.Set("User-Agent", "homeflare")
	client := s.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errors.New("the token was refused (expired or revoked?)")
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound && method != http.MethodGet {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return nil, fmt.Errorf("%s refused (HTTP %d): the token may lack the permission for this, %s", a.Provider, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return nil, fmt.Errorf("%s: HTTP %d: %s", a.Provider, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return resp.Header, nil
	}
	return resp.Header, json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
}

func (s *Service) whoami(ctx context.Context, a store.GitAccount, token string) (string, error) {
	var u struct {
		Login    string `json:"login"`    // GitHub, Forgejo
		Username string `json:"username"` // GitLab
	}
	if _, err := s.api(ctx, a, token, "/user", &u); err != nil {
		return "", err
	}
	if u.Login != "" {
		return u.Login, nil
	}
	if u.Username != "" {
		return u.Username, nil
	}
	return "", errors.New("the provider didn't say whose token this is")
}

// Repos lists the account's repositories, most recently updated first.
func (s *Service) Repos(ctx context.Context, id string) ([]Repo, error) {
	acct, token, err := s.account(id)
	if err != nil {
		return nil, err
	}
	var out []Repo
	const pages = 5
	for page := 1; page <= pages; page++ {
		var batch []Repo
		var more bool
		switch acct.Provider {
		case GitHub:
			var rs []struct {
				FullName      string    `json:"full_name"`
				CloneURL      string    `json:"clone_url"`
				HTMLURL       string    `json:"html_url"`
				DefaultBranch string    `json:"default_branch"`
				Private       bool      `json:"private"`
				PushedAt      time.Time `json:"pushed_at"`
			}
			h, err := s.api(ctx, acct, token, "/user/repos?per_page=100&sort=pushed&affiliation=owner,collaborator,organization_member&page="+strconv.Itoa(page), &rs)
			if err != nil {
				return nil, err
			}
			for _, r := range rs {
				batch = append(batch, Repo{r.FullName, r.CloneURL, r.HTMLURL, r.DefaultBranch, r.Private, r.PushedAt})
			}
			more = strings.Contains(h.Get("Link"), `rel="next"`)
		case GitLab:
			var rs []struct {
				Path           string    `json:"path_with_namespace"`
				HTTPURL        string    `json:"http_url_to_repo"`
				WebURL         string    `json:"web_url"`
				DefaultBranch  string    `json:"default_branch"`
				Visibility     string    `json:"visibility"`
				LastActivityAt time.Time `json:"last_activity_at"`
			}
			h, err := s.api(ctx, acct, token, "/projects?membership=true&order_by=last_activity_at&per_page=100&page="+strconv.Itoa(page), &rs)
			if err != nil {
				return nil, err
			}
			for _, r := range rs {
				batch = append(batch, Repo{r.Path, r.HTTPURL, r.WebURL, r.DefaultBranch, r.Visibility != "public", r.LastActivityAt})
			}
			more = h.Get("X-Next-Page") != ""
		default:
			var rs []struct {
				FullName      string    `json:"full_name"`
				CloneURL      string    `json:"clone_url"`
				HTMLURL       string    `json:"html_url"`
				DefaultBranch string    `json:"default_branch"`
				Private       bool      `json:"private"`
				UpdatedAt     time.Time `json:"updated_at"`
			}
			if _, err := s.api(ctx, acct, token, "/user/repos?limit=50&page="+strconv.Itoa(page), &rs); err != nil {
				return nil, err
			}
			for _, r := range rs {
				batch = append(batch, Repo{r.FullName, r.CloneURL, r.HTMLURL, r.DefaultBranch, r.Private, r.UpdatedAt})
			}
			more = len(rs) == 50
		}
		out = append(out, batch...)
		if !more {
			break
		}
	}
	slices.SortStableFunc(out, func(a, b Repo) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return out, nil
}

// RepoBranches lists a repository's branches, using an account's token,
// a given token, or none.
func (s *Service) RepoBranches(ctx context.Context, repo, accountID, token string) ([]string, string, error) {
	if err := CheckRepoURL(repo); err != nil {
		return nil, "", err
	}
	if token == "" && accountID != "" {
		t, err := s.CloneToken(accountID)
		if err != nil {
			return nil, "", err
		}
		token = t
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return Branches(ctx, s.HTTP, repo, token)
}
