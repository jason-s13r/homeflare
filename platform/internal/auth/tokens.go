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
	"slices"
	"sort"
	"strings"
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

// A policy's resources limit where it applies, as Cloudflare's do:
//
//	com.cloudflare.api.account.<id>   a pool, a Worker outside pools, or
//	                                  Homeflare's own account (everything)
//	com.cloudflare.api.account.*      every account
//	com.homeflare.worker.<name>       one Worker, in a pool or not
//
// A policy naming none of them (as before resources limited tokens)
// covers everything.
const (
	AccountResource = "com.cloudflare.api.account."
	WorkerResource  = "com.homeflare.worker."
)

// Target is what a request acts on: an account ("" for Homeflare-wide
// resources) and, when it's about one, a Worker.
type Target struct {
	Account, Worker string
}

// Scope is what a policy, or a token, covers.
type Scope struct {
	All      bool
	Accounts []string
	Workers  []string
}

// PolicyScope is what a policy covers; main is Homeflare's own account.
func PolicyScope(pol store.Policy, main string) Scope {
	var sc Scope
	named := false
	for k := range pol.Resources {
		if id, ok := strings.CutPrefix(k, AccountResource); ok {
			named = true
			if id == "*" || id == main {
				return Scope{All: true}
			}
			sc.Accounts = append(sc.Accounts, id)
		} else if w, ok := strings.CutPrefix(k, WorkerResource); ok {
			named = true
			sc.Workers = append(sc.Workers, w)
		}
	}
	if !named {
		return Scope{All: true}
	}
	sort.Strings(sc.Accounts)
	sort.Strings(sc.Workers)
	return sc
}

// Covers reports whether the scope reaches t. Homeflare-wide resources
// (t.Account "") need every account.
func (sc Scope) Covers(t Target) bool {
	return sc.All || (t.Account != "" && slices.Contains(sc.Accounts, t.Account)) || (t.Worker != "" && slices.Contains(sc.Workers, t.Worker))
}

// touches reports whether a deny policy's scope reaches any of t: for
// Homeflare-wide resources, anything.
func (sc Scope) touches(t Target) bool {
	return sc.All || t.Account == "" || sc.Covers(t)
}

// CanOn reports whether the token holds perm on t. A deny policy that
// grants perm and reaches t removes it.
func (p Principal) CanOn(perm Permission, t Target, main string) bool {
	allowed := false
	for _, pol := range p.Token.Policies {
		sc := PolicyScope(pol, main)
		for _, g := range pol.PermissionGroups {
			if !grants(g.ID, perm) {
				continue
			}
			scoped := accountScoped(perm)
			if pol.Effect == "deny" {
				if !scoped || sc.touches(t) {
					return false
				}
				continue
			}
			if !scoped || sc.Covers(t) {
				allowed = true
			}
		}
	}
	return allowed
}

// ScopeOf is where the token holds perm, for filtering a listing.
func (p Principal) ScopeOf(perm Permission, main string) Scope {
	var out Scope
	for _, pol := range p.Token.Policies {
		if pol.Effect == "deny" {
			continue
		}
		for _, g := range pol.PermissionGroups {
			if !grants(g.ID, perm) {
				continue
			}
			sc := PolicyScope(pol, main)
			if sc.All {
				return Scope{All: true}
			}
			out.Accounts = append(out.Accounts, sc.Accounts...)
			out.Workers = append(out.Workers, sc.Workers...)
		}
	}
	out.Accounts = slices.DeleteFunc(out.Accounts, func(a string) bool { return !p.CanOn(perm, Target{Account: a}, main) })
	out.Workers = slices.DeleteFunc(out.Workers, func(w string) bool { return !p.CanOn(perm, Target{Account: "-", Worker: w}, main) })
	slices.Sort(out.Accounts)
	slices.Sort(out.Workers)
	return Scope{Accounts: slices.Compact(out.Accounts), Workers: slices.Compact(out.Workers)}
}

// Can reports whether any allow policy grants perm, on any account, and
// no deny policy removes it.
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
