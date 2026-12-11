package cloudflare

// Secrets Store: Cloudflare's /secrets_store API, which `wrangler
// secrets-store` uses. A store holds secrets a Worker binds by store id and
// name (secrets_store_secrets); a value is sealed, never read back over the
// API, and read at run time by a bound Worker only (pool Workers, through
// the platform: see SecretsStoreValue).

import (
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/api"
	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

const (
	codeStoreNotFound  = 1001
	codeSecretNotFound = 1002
	codeSecretExists   = 1003
)

var storeSecretNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)

func registerSecretsStore(mux *http.ServeMux, d *api.Deps, h *handlers) {
	p := prefix + "/accounts/{account_id}/secrets_store/stores"
	read := func(f api.Handler) http.HandlerFunc { return d.Require(auth.WorkersScriptsRead, f) }
	edit := func(f api.Handler) http.HandlerFunc { return d.Require(auth.WorkersScriptsEdit, f) }
	mux.HandleFunc("GET "+p, read(h.listStores))
	mux.HandleFunc("POST "+p, edit(h.createStore))
	mux.HandleFunc("DELETE "+p+"/{store_id}", edit(h.deleteStore))
	mux.HandleFunc("GET "+p+"/{store_id}/secrets", read(h.listStoreSecrets))
	mux.HandleFunc("POST "+p+"/{store_id}/secrets", edit(h.createStoreSecrets))
	mux.HandleFunc("GET "+p+"/{store_id}/secrets/{secret_id}", read(h.getStoreSecret))
	mux.HandleFunc("PATCH "+p+"/{store_id}/secrets/{secret_id}", edit(h.patchStoreSecret))
	mux.HandleFunc("DELETE "+p+"/{store_id}/secrets/{secret_id}", edit(h.deleteStoreSecret))
	mux.HandleFunc("POST "+p+"/{store_id}/secrets/{secret_id}/duplicate", edit(h.duplicateStoreSecret))
}

func storeView(s store.SecretStore, account string) map[string]any {
	return map[string]any{"id": s.ID, "name": s.Name, "account_id": account,
		"created": s.CreatedOn.UTC().Format(time.RFC3339), "modified": s.ModifiedOn.UTC().Format(time.RFC3339)}
}

func storeSecretView(s store.StoreSecret) map[string]any {
	scopes := s.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return map[string]any{"id": s.ID, "name": s.Name, "store_id": s.StoreID, "comment": s.Comment,
		"scopes": scopes, "status": "active",
		"created": s.CreatedOn.UTC().Format(time.RFC3339), "modified": s.ModifiedOn.UTC().Format(time.RFC3339)}
}

func (h *handlers) listStores(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	var out []map[string]any
	h.d.Store.View(func(st store.State) {
		for _, s := range st.SecretStores {
			out = append(out, storeView(s, r.PathValue("account_id")))
		}
	})
	api.List(w, out)
}

func (h *handlers) createStore(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "A store needs a name.")
		return
	}
	now := h.d.Now()
	s := store.SecretStore{ID: auth.NewID(), Name: req.Name, CreatedOn: now, ModifiedOn: now}
	if err := h.d.Store.Update(func(st *store.State) error {
		st.SecretStores = append(st.SecretStores, s)
		return nil
	}); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	api.OK(w, http.StatusOK, storeView(s, r.PathValue("account_id")))
}

func (h *handlers) deleteStore(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.scriptAccountOK(w, r) {
		return
	}
	id, found := r.PathValue("store_id"), false
	if err := h.d.Store.Update(func(st *store.State) error {
		st.SecretStores = slices.DeleteFunc(st.SecretStores, func(s store.SecretStore) bool {
			found = found || s.ID == id
			return s.ID == id
		})
		if found {
			st.StoreSecrets = slices.DeleteFunc(st.StoreSecrets, func(s store.StoreSecret) bool { return s.StoreID == id })
		}
		return nil
	}); err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return
	}
	if !found {
		api.Fail(w, http.StatusNotFound, codeStoreNotFound, "store not found")
		return
	}
	api.OK(w, http.StatusOK, map[string]any{"id": id})
}

// storeExists answers 404 for an unknown store.
func (h *handlers) storeExists(w http.ResponseWriter, r *http.Request) bool {
	if !h.scriptAccountOK(w, r) {
		return false
	}
	id, ok := r.PathValue("store_id"), false
	h.d.Store.View(func(st store.State) {
		for _, s := range st.SecretStores {
			ok = ok || s.ID == id
		}
	})
	if !ok {
		api.Fail(w, http.StatusNotFound, codeStoreNotFound, "store not found")
	}
	return ok
}

func (h *handlers) listStoreSecrets(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.storeExists(w, r) {
		return
	}
	id, search := r.PathValue("store_id"), r.URL.Query().Get("search")
	var out []map[string]any
	h.d.Store.View(func(st store.State) {
		list := append([]store.StoreSecret(nil), st.StoreSecrets...)
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		for _, s := range list {
			if s.StoreID == id && (search == "" || strings.Contains(s.Name, search)) {
				out = append(out, storeSecretView(s))
			}
		}
	})
	api.List(w, out)
}

type storeSecretInput struct {
	Name    string   `json:"name"`
	Value   *string  `json:"value"`
	Scopes  []string `json:"scopes"`
	Comment *string  `json:"comment"`
}

func (h *handlers) createStoreSecrets(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.storeExists(w, r) {
		return
	}
	var in []storeSecretInput
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	id, now := r.PathValue("store_id"), h.d.Now()
	var out []map[string]any
	var failure string
	for _, s := range in {
		if !storeSecretNameRe.MatchString(s.Name) || s.Value == nil {
			api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "Each secret needs a name (letters, digits, - and _) and a value.")
			return
		}
	}
	err := h.d.Store.Update(func(st *store.State) error {
		for _, s := range in {
			if st.FindStoreSecret(id, s.Name) != nil {
				failure = "a secret named " + s.Name + " is already in the store"
				return nil
			}
		}
		for _, s := range in {
			sec := store.StoreSecret{ID: auth.NewID(), StoreID: id, Name: s.Name, Scopes: s.Scopes, CreatedOn: now, ModifiedOn: now,
				Value: store.Secret{Ciphertext: h.d.Deploy.Cipher.Seal(store.SecretStoreSealKey(id), s.Name, *s.Value), ModifiedOn: now}}
			if s.Comment != nil {
				sec.Comment = *s.Comment
			}
			st.StoreSecrets = append(st.StoreSecrets, sec)
			out = append(out, storeSecretView(sec))
		}
		return nil
	})
	switch {
	case err != nil:
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
	case failure != "":
		api.Fail(w, http.StatusConflict, codeSecretExists, failure)
	default:
		api.List(w, out)
	}
}

// withSecret runs f on the store's secret secret_id, under the store's
// write lock when write is set; it answers 404 itself.
func (h *handlers) withSecret(w http.ResponseWriter, r *http.Request, write bool, f func(st *store.State, s *store.StoreSecret)) bool {
	id, sid, found := r.PathValue("store_id"), r.PathValue("secret_id"), false
	run := func(st *store.State) {
		for i := range st.StoreSecrets {
			if s := &st.StoreSecrets[i]; s.StoreID == id && s.ID == sid {
				found = true
				f(st, s)
				return
			}
		}
	}
	var err error
	if write {
		err = h.d.Store.Update(func(st *store.State) error { run(st); return nil })
	} else {
		h.d.Store.View(func(st store.State) { run(&st) })
	}
	if err != nil {
		api.Fail(w, http.StatusInternalServerError, api.CodeInternal, err.Error())
		return false
	}
	if !found {
		api.Fail(w, http.StatusNotFound, codeSecretNotFound, "secret not found")
	}
	return found
}

func (h *handlers) getStoreSecret(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.storeExists(w, r) {
		return
	}
	var out map[string]any
	if h.withSecret(w, r, false, func(_ *store.State, s *store.StoreSecret) { out = storeSecretView(*s) }) {
		api.OK(w, http.StatusOK, out)
	}
}

func (h *handlers) patchStoreSecret(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.storeExists(w, r) {
		return
	}
	var in storeSecretInput
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	now := h.d.Now()
	var out map[string]any
	if h.withSecret(w, r, true, func(_ *store.State, s *store.StoreSecret) {
		if in.Value != nil {
			s.Value = store.Secret{Ciphertext: h.d.Deploy.Cipher.Seal(store.SecretStoreSealKey(s.StoreID), s.Name, *in.Value), ModifiedOn: now}
		}
		if in.Scopes != nil {
			s.Scopes = in.Scopes
		}
		if in.Comment != nil {
			s.Comment = *in.Comment
		}
		s.ModifiedOn = now
		out = storeSecretView(*s)
	}) {
		api.OK(w, http.StatusOK, out)
	}
}

func (h *handlers) deleteStoreSecret(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.storeExists(w, r) {
		return
	}
	var out map[string]any
	if h.withSecret(w, r, true, func(st *store.State, s *store.StoreSecret) {
		out = storeSecretView(*s)
		gone := s.ID
		st.StoreSecrets = slices.DeleteFunc(st.StoreSecrets, func(x store.StoreSecret) bool { return x.ID == gone })
	}) {
		api.OK(w, http.StatusOK, out)
	}
}

func (h *handlers) duplicateStoreSecret(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	if !h.storeExists(w, r) {
		return
	}
	var in storeSecretInput
	if !api.DecodeJSON(w, r, &in) {
		return
	}
	if !storeSecretNameRe.MatchString(in.Name) {
		api.Fail(w, http.StatusBadRequest, api.CodeInvalidRequest, "The copy needs a name (letters, digits, - and _).")
		return
	}
	now := h.d.Now()
	var out map[string]any
	var failure string
	if h.withSecret(w, r, true, func(st *store.State, s *store.StoreSecret) {
		if st.FindStoreSecret(s.StoreID, in.Name) != nil {
			failure = "a secret named " + in.Name + " is already in the store"
			return
		}
		v, err := h.d.Deploy.Cipher.Open(store.SecretStoreSealKey(s.StoreID), s.Name, s.Value.Ciphertext)
		if err != nil {
			failure = "the secret can't be read: " + err.Error()
			return
		}
		cp := store.StoreSecret{ID: auth.NewID(), StoreID: s.StoreID, Name: in.Name, Scopes: s.Scopes, Comment: s.Comment, CreatedOn: now, ModifiedOn: now,
			Value: store.Secret{Ciphertext: h.d.Deploy.Cipher.Seal(store.SecretStoreSealKey(s.StoreID), in.Name, v), ModifiedOn: now}}
		if in.Scopes != nil {
			cp.Scopes = in.Scopes
		}
		if in.Comment != nil {
			cp.Comment = *in.Comment
		}
		st.StoreSecrets = append(st.StoreSecrets, cp)
		out = storeSecretView(cp)
	}) {
		if failure != "" {
			api.Fail(w, http.StatusConflict, codeSecretExists, failure)
			return
		}
		api.OK(w, http.StatusOK, out)
	}
}
