package homeflare

import (
	"encoding/json"
	"testing"

	"github.com/jason-s13r/homeflare/platform/internal/auth"
	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// token makes an API token with groups on resources (none: everywhere).
func (e *env) token(admin string, groups []string, resources map[string]string) string {
	e.t.Helper()
	refs := []map[string]string{}
	for _, g := range groups {
		refs = append(refs, map[string]string{"id": g})
	}
	pol := map[string]any{"effect": "allow", "permission_groups": refs}
	if resources != nil {
		pol["resources"] = resources
	}
	r := e.json("POST", "/client/v4/user/tokens", admin, map[string]any{"name": "t", "policies": []any{pol}})
	if !r.Success {
		e.t.Fatalf("token: %+v", r.Errors)
	}
	var v struct{ Value string }
	_ = json.Unmarshal(r.Result, &v)
	return v.Value
}

func group(name string) string {
	g, ok := auth.FindGroup(name)
	if !ok {
		panic(name)
	}
	return g.ID
}

func TestTokenLimitedToPoolsAndWorkers(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	for _, n := range []string{"shop", "lab"} {
		if r := e.json("POST", "/homeflare/v1/pools", admin, map[string]string{"name": n}); !r.Success {
			t.Fatalf("pool %s: %+v", n, r.Errors)
		}
	}
	var shop, lab string
	e.st.View(func(st store.State) { shop, lab = st.FindPool("shop").ID, st.FindPool("lab").ID })
	read := group("Workers Scripts Read")
	tok := e.token(admin, []string{read}, map[string]string{auth.AccountResource + shop: "*"})

	r := e.do("GET", "/client/v4/accounts", tok, nil, "")
	var accts []struct{ ID string }
	_ = json.Unmarshal(r.Result, &accts)
	if r.Status != 200 || len(accts) != 1 || accts[0].ID != shop {
		t.Fatalf("accounts: %d %s", r.Status, r.Result)
	}
	if r := e.do("GET", "/client/v4/accounts/"+shop+"/workers/scripts", tok, nil, ""); r.Status != 200 {
		t.Fatalf("own pool: %d %+v", r.Status, r.Errors)
	}
	if r := e.do("GET", "/client/v4/accounts/shop/workers/scripts", tok, nil, ""); r.Status != 200 {
		t.Fatalf("own pool by name: %d %+v", r.Status, r.Errors)
	}
	for _, path := range []string{"/client/v4/accounts/" + lab + "/workers/scripts", "/client/v4/accounts/" + lab, "/homeflare/v1/pools", "/homeflare/v1/usage"} {
		if r := e.do("GET", path, tok, nil, ""); r.Status != 403 && r.Status != 404 {
			t.Fatalf("%s: %d", path, r.Status)
		}
	}
	if r := e.do("GET", "/homeflare/v1/apps", tok, nil, ""); r.Status != 200 {
		t.Fatalf("apps list: %d", r.Status)
	}

	// One Worker: its routes, not another's.
	wt := e.token(admin, []string{read}, map[string]string{auth.WorkerResource + "blog": "*"})
	if r := e.do("GET", "/homeflare/v1/apps/blog/vars", wt, nil, ""); r.Status == 403 {
		t.Fatalf("own Worker: %+v", r.Errors)
	}
	if r := e.do("GET", "/homeflare/v1/apps/shop-front/vars", wt, nil, ""); r.Status != 403 {
		t.Fatalf("another Worker: %d", r.Status)
	}

	// A limited token can't make a token for more than it reaches.
	tw := e.token(admin, []string{read, group("API Tokens Write")}, map[string]string{auth.AccountResource + shop: "*"})
	if r := e.json("POST", "/client/v4/user/tokens", tw, map[string]any{"name": "x", "policies": []any{map[string]any{
		"effect": "allow", "permission_groups": []any{map[string]string{"id": read}}, "resources": map[string]string{auth.AccountResource + lab: "*"}}}}); r.Status != 403 {
		t.Fatalf("widened a token: %d", r.Status)
	}
	if r := e.json("POST", "/client/v4/user/tokens", tw, map[string]any{"name": "x", "policies": []any{map[string]any{
		"effect": "allow", "permission_groups": []any{map[string]string{"id": read}}, "resources": map[string]string{auth.AccountResource + shop: "*"}}}}); !r.Success {
		t.Fatalf("same scope: %+v", r.Errors)
	}
}

func TestFinerGroups(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	tail := e.token(admin, []string{group("Workers Tail Read")}, nil)
	if r := e.do("GET", "/homeflare/v1/apps/blog/vars", tail, nil, ""); r.Status != 403 {
		t.Fatalf("tail token read vars: %d", r.Status)
	}
	if r := e.do("GET", "/homeflare/v1/apps/blog/logs", tail, nil, ""); r.Status == 403 {
		t.Fatalf("tail token logs: %+v", r.Errors)
	}
	// Workers Scripts Read still reaches what it did before the split.
	old := e.token(admin, []string{group("Workers Scripts Read")}, nil)
	for _, path := range []string{"/homeflare/v1/usage", "/homeflare/v1/pools", "/homeflare/v1/apps/blog/logs"} {
		if r := e.do("GET", path, old, nil, ""); r.Status == 403 {
			t.Fatalf("%s: %+v", path, r.Errors)
		}
	}
	dns := e.token(admin, []string{group("DNS Read")}, nil)
	if r := e.do("GET", "/homeflare/v1/dns", dns, nil, ""); r.Status == 403 {
		t.Fatalf("dns read: %+v", r.Errors)
	}
	if r := e.json("PUT", "/homeflare/v1/dns/settings", dns, map[string]any{}); r.Status != 403 {
		t.Fatalf("dns write with read: %d", r.Status)
	}
}
