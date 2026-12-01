// Package auth handles API tokens, Cloudflare-style: user-owned bearer tokens
// with policies made of permission groups. Tokens are shown once and stored as
// SHA-256 hashes.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

var (
	ErrInvalidToken = errors.New("invalid API token")
	ErrForbidden    = errors.New("token lacks permission")
)

// NewID returns a 32-character hex ID, the shape Cloudflare uses for most IDs.
func NewID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// NewSecret returns a 40-character URL-safe token value.
func NewSecret() string {
	b := make([]byte, 30)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Hash returns the stored form of a token or setup secret.
func Hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Principal is the caller behind a verified token.
type Principal struct {
	Token store.Token
	User  store.User
}

// Can reports whether any allow policy grants one of the permission groups
// and no deny policy removes it.
func (p Principal) Can(perm Permission) bool {
	allowed := false
	for _, pol := range p.Token.Policies {
		for _, g := range pol.PermissionGroups {
			if !grants(g.ID, perm) {
				continue
			}
			if pol.Effect == "deny" {
				return false
			}
			allowed = true
		}
	}
	return allowed
}

// Verify finds the active, unexpired token matching secret and its owner.
func Verify(st store.State, secret string, now time.Time) (Principal, error) {
	if secret == "" {
		return Principal{}, ErrInvalidToken
	}
	h := Hash(secret)
	for _, t := range st.Tokens {
		if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(h)) != 1 {
			continue
		}
		if t.Status != "active" || (t.ExpiresOn != nil && now.After(*t.ExpiresOn)) {
			return Principal{}, ErrInvalidToken
		}
		for _, u := range st.Users {
			if u.ID == t.UserID {
				return Principal{Token: t, User: u}, nil
			}
		}
		return Principal{}, ErrInvalidToken
	}
	return Principal{}, ErrInvalidToken
}

// TokenStatus reports a token's effective status ("active", "disabled", "expired").
func TokenStatus(t store.Token, now time.Time) string {
	if t.Status == "active" && t.ExpiresOn != nil && now.After(*t.ExpiresOn) {
		return "expired"
	}
	return t.Status
}
