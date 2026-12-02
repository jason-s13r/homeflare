package builds

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrBadSignature means the webhook's signature didn't match the secret.
var ErrBadSignature = errors.New("webhook signature doesn't match")

// Push is what a webhook says about a push.
type Push struct {
	Branch  string
	Commit  string
	Author  string
	Message string
	Deleted bool
}

// VerifyWebhook checks a webhook against the app's secret. It accepts
// GitHub's and Forgejo/Gitea's HMAC-SHA256 signatures and GitLab's token.
func VerifyWebhook(h http.Header, body []byte, secret string) error {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := mac.Sum(nil)
	for _, name := range []string{"X-Hub-Signature-256", "X-Forgejo-Signature", "X-Gitea-Signature", "X-Gogs-Signature"} {
		v := h.Get(name)
		if v == "" {
			continue
		}
		got, err := hex.DecodeString(strings.TrimPrefix(v, "sha256="))
		if err == nil && hmac.Equal(got, want) {
			return nil
		}
		return ErrBadSignature
	}
	if v := h.Get("X-Gitlab-Token"); v != "" {
		if subtle.ConstantTimeCompare([]byte(v), []byte(secret)) == 1 {
			return nil
		}
		return ErrBadSignature
	}
	return fmt.Errorf("%w: no signature header (set the webhook's secret)", ErrBadSignature)
}

// Event names the webhook's event: "push", "ping", or something else.
func Event(h http.Header) string {
	for _, name := range []string{"X-GitHub-Event", "X-Forgejo-Event", "X-Gitea-Event", "X-Gogs-Event"} {
		if v := h.Get(name); v != "" {
			return v
		}
	}
	switch h.Get("X-Gitlab-Event") {
	case "Push Hook":
		return "push"
	case "":
		return ""
	default:
		return "other"
	}
}

// ParsePush reads a push payload (GitHub, Forgejo/Gitea and GitLab share
// these fields).
func ParsePush(body []byte) (Push, error) {
	var p struct {
		Ref         string `json:"ref"`
		After       string `json:"after"`
		CheckoutSHA string `json:"checkout_sha"`
		Deleted     bool   `json:"deleted"`
		HeadCommit  *struct {
			ID      string `json:"id"`
			Message string `json:"message"`
			Author  struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"head_commit"`
		Commits []struct {
			ID      string `json:"id"`
			Message string `json:"message"`
			Author  struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"commits"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return Push{}, fmt.Errorf("push payload: %w", err)
	}
	branch, ok := strings.CutPrefix(p.Ref, "refs/heads/")
	if !ok {
		return Push{Branch: ""}, nil // a tag
	}
	out := Push{Branch: branch, Commit: p.After, Deleted: p.Deleted || strings.Trim(p.After, "0") == ""}
	if p.CheckoutSHA != "" {
		out.Commit = p.CheckoutSHA
	}
	switch {
	case p.HeadCommit != nil:
		out.Author, out.Message = p.HeadCommit.Author.Name, p.HeadCommit.Message
	default:
		for _, c := range p.Commits {
			if c.ID == out.Commit {
				out.Author, out.Message = c.Author.Name, c.Message
			}
		}
	}
	return out, nil
}

// Webhook handles a push for app: verifies it and queues a build when it's
// for the configured branch. It returns a short note for the sender.
func (s *Service) Webhook(app string, h http.Header, body []byte) (string, error) {
	g, err := s.config(app)
	if err != nil {
		return "", err
	}
	if err := VerifyWebhook(h, body, s.WebhookSecret(app, g)); err != nil {
		return "", err
	}
	switch Event(h) {
	case "ping":
		return "pong", nil
	case "push", "":
	default:
		return "ignored: not a push", nil
	}
	p, err := ParsePush(body)
	if err != nil {
		return "", err
	}
	if p.Branch != g.Branch {
		return fmt.Sprintf("ignored: builds run for %s", g.Branch), nil
	}
	if p.Deleted {
		return "ignored: branch deleted", nil
	}
	b, err := s.Trigger(app, "push", p.Commit, p.Author, p.Message)
	if err != nil {
		return "", err
	}
	return "queued build " + b.ID, nil
}
