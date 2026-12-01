// Package store keeps the platform's state.
//
// v1 is a single JSON file written atomically, which is plenty for one
// installation with a handful of users, tokens and apps. The State type is the
// boundary: a SQLite-backed store can replace this without touching callers.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type State struct {
	Account   Account   `json:"account"`
	Users     []User    `json:"users"`
	Tokens    []Token   `json:"tokens"`
	Apps      []App     `json:"apps"`
	Sessions  []Session `json:"sessions,omitempty"`
	SetupHash string    `json:"setup_hash,omitempty"`
}

type Account struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedOn time.Time `json:"created_on"`
}

type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	Email        string    `json:"email,omitempty"`
	PasswordHash string    `json:"password_hash,omitempty"`
	CreatedOn    time.Time `json:"created_on"`
}

// Session is a Dashboard login. Only the hash of the session ID is stored.
type Session struct {
	Hash      string    `json:"hash"`
	UserID    string    `json:"user_id"`
	CreatedOn time.Time `json:"created_on"`
	ExpiresOn time.Time `json:"expires_on"`
}

type Token struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	Name       string     `json:"name"`
	Hash       string     `json:"hash"`
	Status     string     `json:"status"` // active | disabled
	Policies   []Policy   `json:"policies"`
	IssuedOn   time.Time  `json:"issued_on"`
	ModifiedOn time.Time  `json:"modified_on"`
	ExpiresOn  *time.Time `json:"expires_on,omitempty"`
	LastUsedOn *time.Time `json:"last_used_on,omitempty"`
}

type Policy struct {
	ID               string            `json:"id"`
	Effect           string            `json:"effect"` // allow | deny
	Resources        map[string]string `json:"resources"`
	PermissionGroups []PermissionRef   `json:"permission_groups"`
}

type PermissionRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type App struct {
	Name        string            `json:"name"`
	CreatedOn   time.Time         `json:"created_on"`
	ModifiedOn  time.Time         `json:"modified_on"`
	Deployments []Deployment      `json:"deployments"`
	Secrets     map[string]Secret `json:"secrets,omitempty"`
}

// Secret is an encrypted Worker secret (AES-GCM, see package secrets).
type Secret struct {
	Ciphertext []byte    `json:"ciphertext"`
	ModifiedOn time.Time `json:"modified_on"`
}

// Current is the active deployment, if any.
func (a App) Current() (Deployment, bool) {
	if n := len(a.Deployments); n > 0 {
		return a.Deployments[n-1], true
	}
	return Deployment{}, false
}

// FindApp returns a pointer into st.Apps, or nil.
func (st *State) FindApp(name string) *App {
	for i := range st.Apps {
		if st.Apps[i].Name == name {
			return &st.Apps[i]
		}
	}
	return nil
}

type Deployment struct {
	ID             string    `json:"id"`              // Homeflare deployment ID (also exposed via version_metadata)
	Build          string    `json:"build"`           // stored project upload this deployment ran from
	RuntimeVersion string    `json:"runtime_version"` // the runtime's own version ID
	CreatedOn      time.Time `json:"created_on"`
	Env            string    `json:"env,omitempty"`
	Source         string    `json:"source,omitempty"` // "upload", "secrets", "rollback", later "git:<sha>"
	Warnings       []string  `json:"warnings,omitempty"`
}

// Store serialises access to State and persists every change.
type Store struct {
	mu    sync.RWMutex
	path  string
	state State
}

// Open loads the state file, creating an empty state if it doesn't exist.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, err
	}
	if err := json.Unmarshal(b, &s.state); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return s, nil
}

// View runs fn with a read-only copy of the state.
func (s *Store) View(fn func(State)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(clone(s.state))
}

// Update runs fn on a copy of the state and persists it if fn succeeds.
// If fn or the write fails, the in-memory state is unchanged.
func (s *Store) Update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := clone(s.state)
	if err := fn(&next); err != nil {
		return err
	}
	if err := s.write(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

func (s *Store) write(st State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".state-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// clone deep-copies the state through JSON; the state is small.
func clone(st State) State {
	b, err := json.Marshal(st)
	if err != nil {
		panic(err)
	}
	var out State
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return out
}
