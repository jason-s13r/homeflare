// Package registry fronts Homeflare's container image registry: a plain
// CNCF Distribution registry (homeflare-registry, on the homeflare network,
// images on a Podman volume) behind the platform, which checks credentials
// the way Cloudflare's managed registry does. Wrangler asks the API for
// short-lived credentials (/containers/registries/{domain}/credentials),
// runs `docker login` with them and pushes; Homeflare API tokens work as
// the password too. Pulls need read access, everything else write.
//
// Caddy serves it at registry.<HOMEFLARE_DOMAIN>, so the host's Podman
// (which does the pushing and pulling for Wrangler and celld deploy) reaches
// it with the wildcard certificate.
package registry

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// tokenPrefix marks a credential minted by Credentials.
const tokenPrefix = "hfr1."

type Service struct {
	Upstream *url.URL // the registry, e.g. http://homeflare-registry:5000
	Host     string   // what clients push to, e.g. registry.homeflare.example.com
	Key      []byte   // signs minted credentials
	Store    *store.Store
	Now      func() time.Time
	HTTP     *http.Client // for the catalog's upstream calls

	proxy *httputil.ReverseProxy
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Credential is a username and password for `docker login`.
type Credential struct {
	Username string    `json:"username"`
	Password string    `json:"password"`
	Expires  time.Time `json:"-"`
}

type claims struct {
	Exp  int64 `json:"exp"`
	Push bool  `json:"push"`
}

// Credentials mints a login good for ttl: push (and pull), or pull only.
func (s *Service) Credentials(push bool, ttl time.Duration) Credential {
	exp := s.now().Add(ttl)
	body, _ := json.Marshal(claims{Exp: exp.Unix(), Push: push})
	payload := base64.RawURLEncoding.EncodeToString(body)
	return Credential{Username: "v1", Password: tokenPrefix + payload + "." + s.sign(payload), Expires: exp}
}

func (s *Service) sign(payload string) string {
	m := hmac.New(sha256.New, s.Key)
	m.Write([]byte("homeflare-registry:" + payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// allowed says whether a Basic password may pull, or push too.
func (s *Service) allowed(password string, push bool) bool {
	if rest, ok := strings.CutPrefix(password, tokenPrefix); ok {
		payload, sig, ok := strings.Cut(rest, ".")
		if !ok || !hmac.Equal([]byte(sig), []byte(s.sign(payload))) {
			return false
		}
		body, err := base64.RawURLEncoding.DecodeString(payload)
		var c claims
		if err != nil || json.Unmarshal(body, &c) != nil || s.now().Unix() > c.Exp {
			return false
		}
		return c.Push || !push
	}
	if s.Store == nil {
		return false
	}
	var p auth.Principal
	var err error
	var main string
	s.Store.View(func(st store.State) { p, err = auth.Verify(st, password, s.now()); main = st.Account.ID })
	if err != nil {
		return false
	}
	// The registry holds every Worker's images: a token as the password
	// needs its permission everywhere (a limited one uses the credentials
	// the containers API hands out for its account).
	if push {
		return p.CanOn(auth.WorkersScriptsEdit, auth.Target{}, main)
	}
	return p.CanOn(auth.WorkersScriptsRead, auth.Target{}, main)
}

// AuthFile writes a containers-auth.json for this registry with a pull
// credential good for a year, for `celld deploy`'s pulls (REGISTRY_AUTH_FILE).
func (s *Service) AuthFile(path string) error {
	c := s.Credentials(false, 365*24*time.Hour)
	auth := base64.StdEncoding.EncodeToString([]byte(c.Username + ":" + c.Password))
	body, _ := json.Marshal(map[string]any{"auths": map[string]any{s.Host: map[string]string{"auth": auth}}})
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o600)
}

func registryError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="Homeflare registry"`)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]string{{"code": code, "message": msg}}})
}

// ServeHTTP serves /v2/: checks the Basic credentials, answers the
// catalog with tags as Cloudflare's registry does (?tags=true), and proxies
// the rest.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, password, ok := r.BasicAuth()
	push := r.Method != http.MethodGet && r.Method != http.MethodHead
	if !ok || !s.allowed(password, push) {
		registryError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
		return
	}
	if r.URL.Path == "/v2/_catalog" && r.URL.Query().Get("tags") == "true" && r.Method == http.MethodGet {
		s.catalogWithTags(w, r)
		return
	}
	if s.proxy == nil {
		s.proxy = httputil.NewSingleHostReverseProxy(s.Upstream)
		s.proxy.FlushInterval = -1
	}
	r.Header.Del("Authorization")
	s.proxy.ServeHTTP(w, r)
}

func (s *Service) get(r *http.Request, path string, v any) error {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, s.Upstream.String()+path, nil)
	if err != nil {
		return err
	}
	client := s.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("registry: %s %s", res.Status, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(res.Body).Decode(v)
}

// Repositories lists every repository with its tags.
func (s *Service) Repositories(r *http.Request) (map[string][]string, error) {
	var cat struct {
		Repositories []string `json:"repositories"`
	}
	if err := s.get(r, "/v2/_catalog?n="+strconv.Itoa(10000), &cat); err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, repo := range cat.Repositories {
		var tl struct {
			Tags []string `json:"tags"`
		}
		if err := s.get(r, "/v2/"+repo+"/tags/list", &tl); err != nil {
			return nil, err
		}
		sort.Strings(tl.Tags)
		out[repo] = tl.Tags
	}
	return out, nil
}

func (s *Service) catalogWithTags(w http.ResponseWriter, r *http.Request) {
	repos, err := s.Repositories(r)
	if err != nil {
		registryError(w, http.StatusBadGateway, "UNKNOWN", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"repositories": repos})
}

// ErrNoRegistry is returned when containers are off.
var ErrNoRegistry = errors.New("Homeflare's container registry is off (HOMEFLARE_CONTAINERS=on runs it)")
