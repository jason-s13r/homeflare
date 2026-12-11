package celld

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddDoor(t *testing.T) {
	work := t.TempDir()
	cfg := map[string]any{
		"name": "app",
		"main": "src/index.js",
		"durable_objects": map[string]any{"bindings": []any{
			map[string]any{"name": "ROOMS", "class_name": "Room"},
			map[string]any{"name": "ROOMS2", "class_name": "Room"},
			map[string]any{"name": "OTHER", "class_name": "Theirs", "script_name": "other"},
		}},
	}
	if err := addDoor(work, cfg, "k3y", nil); err != nil {
		t.Fatal(err)
	}
	if cfg["main"] != "__homeflare_door.js" {
		t.Fatalf("main = %v", cfg["main"])
	}
	b, err := os.ReadFile(filepath.Join(work, "__homeflare_door.js"))
	if err != nil || !strings.Contains(string(b), `from "./src/index.js"`) || !strings.Contains(string(b), "export class Room extends app.Room") || strings.Contains(string(b), "Theirs") {
		t.Fatalf("door module:\n%s %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(work, "__homeflare_door_lib.js")); err != nil {
		t.Fatal(err)
	}
	// celld allows one binding per class: the door uses the Worker's own.
	if list := cfg["durable_objects"].(map[string]any)["bindings"].([]any); len(list) != 3 {
		t.Fatalf("bindings = %v", list)
	}
	vars := cfg["vars"].(map[string]any)
	if vars["__HOMEFLARE_DOOR"] != "k3y" || vars["__HOMEFLARE_DOOR_NS"] != `{"Room":"ROOMS"}` {
		t.Fatalf("vars = %v", vars)
	}

	// No classes of its own: left as it is.
	plain := map[string]any{"name": "p", "main": "index.js"}
	if err := addDoor(t.TempDir(), plain, "k", nil); err != nil || plain["main"] != "index.js" || plain["vars"] != nil {
		t.Fatalf("plain = %v, %v", plain, err)
	}

	// Storage bindings alone: metered, behind the door.
	st := map[string]any{"name": "s", "main": "index.js", "d1_databases": []any{map[string]any{"binding": "DB", "database_id": "x"}}, "r2_buckets": []any{map[string]any{"binding": "FILES"}}}
	if err := addDoor(t.TempDir(), st, "k", &meterTarget{App: "s", URL: "http://p/u", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if st["main"] != "__homeflare_door.js" || st["vars"].(map[string]any)["__HOMEFLARE_DOOR_METER"] != `{"app":"s","bindings":{"DB":"d1","FILES":"r2"},"token":"t","url":"http://p/u"}` {
		t.Fatalf("metered = %v", st)
	}
}
