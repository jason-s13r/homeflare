package celld

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime/door"
)

// meterTarget is where the wrapper's meter posts counts.
type meterTarget struct{ App, URL, Token string }

// addDoor puts the door in front of the project's main module. The door
// reaches each of the Worker's own Durable Object classes through the
// Worker's own binding to it (celld allows one binding per class), named
// in the var Binding+"_NS"; the door key is the var Binding. With meter,
// the Worker's D1, KV and R2 bindings are counted (the var Binding+"_METER";
// celld doesn't meter them itself). A Worker with neither is left as it is.
func addDoor(work string, cfg map[string]any, key string, meter *meterTarget) error {
	main, _ := cfg["main"].(string)
	if main == "" {
		return nil
	}
	dos, _ := cfg["durable_objects"].(map[string]any)
	list, _ := dos["bindings"].([]any)
	via := map[string]string{} // class -> the Worker's binding to it
	var classes []string
	for _, b := range list {
		m, _ := b.(map[string]any)
		cls, _ := m["class_name"].(string)
		name, _ := m["name"].(string)
		script, _ := m["script_name"].(string)
		if cls == "" || name == "" || (script != "" && script != cfg["name"]) || via[cls] != "" || !door.JSIdent.MatchString(cls) {
			continue
		}
		via[cls] = name
		classes = append(classes, cls)
	}
	metered := map[string]string{}
	if meter != nil && meter.URL != "" {
		for _, k := range [][2]string{{"d1_databases", "d1"}, {"kv_namespaces", "kv"}, {"r2_buckets", "r2"}} {
			list, _ := cfg[k[0]].([]any)
			for _, b := range list {
				m, _ := b.(map[string]any)
				if name, _ := m["binding"].(string); name != "" {
					metered[name] = k[1]
				}
			}
		}
	}
	if len(classes) == 0 && len(metered) == 0 {
		return nil
	}
	sort.Strings(classes)
	if err := os.WriteFile(filepath.Join(work, door.ModuleName), []byte(door.Module(main, classes)), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, door.LibName), []byte(door.Lib), 0o600); err != nil {
		return err
	}
	cfg["main"] = door.ModuleName
	vars, _ := cfg["vars"].(map[string]any)
	if vars == nil {
		vars = map[string]any{}
	}
	vars[door.Binding] = key
	if len(metered) > 0 {
		b, err := json.Marshal(map[string]any{"app": meter.App, "url": meter.URL, "token": meter.Token, "bindings": metered})
		if err != nil {
			return err
		}
		vars[door.Binding+"_METER"] = string(b)
	}
	b, err := json.Marshal(via) // celld's vars are strings
	if err != nil {
		return err
	}
	vars[door.Binding+"_NS"] = string(b)
	cfg["vars"] = vars
	return nil
}

// Door sends a request to one Durable Object of app through its door: op is
// export, import, kv or query; the object is ?name= (as idFromName takes it)
// or ?id=.
func (r *Runtime) Door(ctx context.Context, app, class, op, name, id string, body io.Reader, extra map[string]string) (int, []byte, error) {
	if r.DoorKey == nil {
		return 0, nil, fmt.Errorf("celld apps have no door here")
	}
	q := url.Values{}
	if name != "" {
		q.Set("name", name)
	} else {
		q.Set("id", id)
	}
	for k, v := range extra {
		q.Set(k, v)
	}
	method := http.MethodGet
	if op == "import" || op == "query" {
		method = http.MethodPost
	}
	base := "http://homeflare-runtime-" + app + ":8080"
	if r.DoorURL != nil {
		base = r.DoorURL(app)
	}
	u := base + door.Path + url.PathEscape(class) + "/" + url.PathEscape(op) + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set(door.Header, r.DoorKey(app))
	res, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%s's runtime: %w", app, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if res.StatusCode == http.StatusNotFound && len(b) > 0 && b[0] != '{' {
		// The Worker's own 404: deployed before it had a door.
		return http.StatusConflict, []byte(`{"error":"` + app + ` was deployed before Homeflare could read celld Durable Objects: deploy it again to browse them"}`), nil
	}
	return res.StatusCode, b, err
}
