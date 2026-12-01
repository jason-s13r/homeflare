// Package workers turns Cloudflare-style script uploads (what `wrangler
// deploy` sends) into Wrangler projects that the deploy service can store and
// deploy, and implements the static-assets upload flow that goes with them.
package workers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
)

// ManifestEntry is one file in Wrangler's asset manifest.
type ManifestEntry struct {
	Hash string `json:"hash"`
	Size int64  `json:"size"`
}

var (
	hashRe = regexp.MustCompile(`^[0-9a-f]{32,64}$`)

	ErrBadToken = errors.New("invalid or expired assets upload token")
)

// Assets stores asset files by content hash and tracks upload sessions.
//
// The flow matches Cloudflare's: Wrangler sends a manifest (path -> hash) and
// gets back an upload JWT plus the hashes it still has to upload. Uploading
// the last of them returns a completion JWT, which the script upload's
// metadata carries to say which manifest the deployment uses.
type Assets struct {
	Dir string // <Dir>/<hash[:2]>/<hash>
	Key []byte // signs session tokens
	Now func() time.Time

	mu       sync.Mutex
	sessions map[string]*session
}

type session struct {
	app      string
	manifest map[string]ManifestEntry
	missing  map[string]bool
	complete bool
	expires  time.Time
}

const sessionTTL = time.Hour

// Start begins an upload session for an app's manifest. It returns the
// upload token and the hashes Wrangler still has to send, in buckets.
func (a *Assets) Start(app string, manifest map[string]ManifestEntry) (string, [][]string, error) {
	missing := map[string]bool{}
	var need []string
	for path, e := range manifest {
		if !hashRe.MatchString(e.Hash) {
			return "", nil, fmt.Errorf("asset %q: invalid hash", path)
		}
		if _, err := cleanAssetPath(path); err != nil {
			return "", nil, err
		}
		if !missing[e.Hash] && !a.has(e.Hash) {
			missing[e.Hash] = true
			need = append(need, e.Hash)
		}
	}
	s := &session{app: app, manifest: manifest, missing: missing, expires: a.Now().Add(sessionTTL)}
	id := auth.NewID()
	a.mu.Lock()
	if a.sessions == nil {
		a.sessions = map[string]*session{}
	}
	a.gc()
	a.sessions[id] = s
	a.mu.Unlock()
	kind := "upload"
	if len(need) == 0 {
		s.complete = true
		kind = "complete"
	}
	tok, err := a.token(id, kind, s.expires)
	return tok, bucket(need, 50), err
}

// Upload stores files (hash -> content) for an upload token. Once every
// missing file is present it returns the completion token.
func (a *Assets) Upload(tok string, files map[string][]byte) (string, error) {
	id, err := a.verify(tok, "upload")
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	s := a.sessions[id]
	a.mu.Unlock()
	if s == nil {
		return "", ErrBadToken
	}
	for h, b := range files {
		if !hashRe.MatchString(h) {
			return "", fmt.Errorf("invalid hash %q", h)
		}
		if err := a.put(h, b); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for h := range files {
		delete(s.missing, h)
	}
	if len(s.missing) > 0 {
		return "", nil
	}
	s.complete = true
	return a.token(id, "complete", s.expires)
}

// Manifest returns the manifest behind a completion token, for app.
func (a *Assets) Manifest(tok, app string) (map[string]ManifestEntry, error) {
	id, err := a.verify(tok, "complete")
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	s := a.sessions[id]
	a.mu.Unlock()
	if s == nil || !s.complete || s.app != app {
		return nil, ErrBadToken
	}
	return s.manifest, nil
}

// Materialize writes the files of a manifest (path -> hash) under dir.
func (a *Assets) Materialize(files map[string]string, dir string) error {
	for path, h := range files {
		rel, err := cleanAssetPath(path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(a.blob(h))
		if err != nil {
			return fmt.Errorf("asset %s: %w", path, err)
		}
		target := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func cleanAssetPath(p string) (string, error) {
	rel := filepath.Clean(strings.TrimPrefix(p, "/"))
	if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid asset path %q", p)
	}
	return rel, nil
}

func (a *Assets) blob(h string) string { return filepath.Join(a.Dir, h[:2], h) }

func (a *Assets) has(h string) bool {
	_, err := os.Stat(a.blob(h))
	return err == nil
}

func (a *Assets) put(h string, b []byte) error {
	p := a.blob(h)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp-" + auth.NewID()
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// gc drops expired sessions; a.mu must be held.
func (a *Assets) gc() {
	now := a.Now()
	for id, s := range a.sessions {
		if now.After(s.expires) {
			delete(a.sessions, id)
		}
	}
}

func bucket(hashes []string, size int) [][]string {
	out := [][]string{}
	for len(hashes) > 0 {
		n := min(size, len(hashes))
		out = append(out, hashes[:n])
		hashes = hashes[n:]
	}
	return out
}

// Tokens are JWTs (HS256) because Wrangler decodes them to read the expiry.

type claims struct {
	Sub  string `json:"sub"`
	Kind string `json:"kind"`
	Exp  int64  `json:"exp"`
}

var jwtHeader = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

func (a *Assets) token(id, kind string, exp time.Time) (string, error) {
	body, err := json.Marshal(claims{Sub: id, Kind: kind, Exp: exp.Unix()})
	if err != nil {
		return "", err
	}
	msg := jwtHeader + "." + base64.RawURLEncoding.EncodeToString(body)
	return msg + "." + a.sign(msg), nil
}

func (a *Assets) verify(tok, kind string) (string, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return "", ErrBadToken
	}
	msg := parts[0] + "." + parts[1]
	if !hmac.Equal([]byte(a.sign(msg)), []byte(parts[2])) {
		return "", ErrBadToken
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", ErrBadToken
	}
	var c claims
	if json.Unmarshal(body, &c) != nil || c.Kind != kind || a.Now().Unix() > c.Exp {
		return "", ErrBadToken
	}
	return c.Sub, nil
}

func (a *Assets) sign(msg string) string {
	m := hmac.New(sha256.New, a.Key)
	m.Write([]byte(msg))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}
