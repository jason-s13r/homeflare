package auth

import (
	"crypto/subtle"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// SessionTTL is how long a Dashboard login lasts.
const SessionTTL = 7 * 24 * time.Hour

// sessionTokenID marks principals that come from a Dashboard session.
const sessionTokenID = "session"

// VerifySession finds the user behind a session cookie value. Sessions act
// with the user's full permissions (single-user mode: every user is an admin).
func VerifySession(st store.State, secret string, now time.Time) (Principal, error) {
	if secret == "" {
		return Principal{}, ErrInvalidToken
	}
	h := Hash(secret)
	for _, s := range st.Sessions {
		if subtle.ConstantTimeCompare([]byte(s.Hash), []byte(h)) != 1 || now.After(s.ExpiresOn) {
			continue
		}
		for _, u := range st.Users {
			if u.ID == s.UserID {
				return Principal{User: u, Token: store.Token{
					ID: sessionTokenID, UserID: u.ID, Name: "Dashboard session", Status: "active",
					Policies: []store.Policy{{Effect: "allow", PermissionGroups: []store.PermissionRef{{ID: AdminGroupID}}}},
				}}, nil
			}
		}
	}
	return Principal{}, ErrInvalidToken
}

// FromSession reports whether the principal is a Dashboard session rather than an API token.
func (p Principal) FromSession() bool { return p.Token.ID == sessionTokenID }
